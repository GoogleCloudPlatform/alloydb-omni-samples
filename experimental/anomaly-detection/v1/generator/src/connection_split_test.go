package main

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protodelim"

	genpb "github.com/GoogleCloudPlatform/alloydb-omni-samples/experimental/anomaly-detection/v1/generator/proto"
)

// encodeConnectionEventsAt writes one ConnectionEvent per timestamp, in the given order.
func encodeConnectionEventsAt(t *testing.T, timestampsMs ...int64) []byte {
	t.Helper()
	var encoded bytes.Buffer
	for _, timestampMs := range timestampsMs {
		event := &genpb.ConnectionEvent{}
		event.SetTimestampMs(timestampMs)
		if _, err := protodelim.MarshalTo(&encoded, event); err != nil {
			t.Fatalf("Failed to encode connection event: %v", err)
		}
	}
	return encoded.Bytes()
}

func readEventTimestamps(t *testing.T, data []byte) []int64 {
	t.Helper()
	var timestampsMs []int64
	for _, event := range readConnectionLogs(t, data) {
		timestampsMs = append(timestampsMs, event.GetTimestampMs())
	}
	return timestampsMs
}

func TestSplitConnectionEvents(t *testing.T) {
	// Training ends at 100 and validation at 200. Boundary timestamps go to the later split.
	input := encodeConnectionEventsAt(t, 10, 99, 100, 150, 150, 199, 200, 250)
	var trainingOutput, validationOutput, testOutput bytes.Buffer
	counts, err := splitConnectionEvents(bufio.NewReader(bytes.NewReader(input)), 100, 200, &trainingOutput, &validationOutput, &testOutput)
	if err != nil {
		t.Fatalf("splitConnectionEvents() error = %v", err)
	}

	tests := []struct {
		split string
		got   []int64
		want  []int64
	}{
		{"training", readEventTimestamps(t, trainingOutput.Bytes()), []int64{10, 99}},
		{"validation", readEventTimestamps(t, validationOutput.Bytes()), []int64{100, 150, 150, 199}},
		{"test", readEventTimestamps(t, testOutput.Bytes()), []int64{200, 250}},
	}
	for _, test := range tests {
		if len(test.got) != len(test.want) {
			t.Errorf("%s timestamps = %v, want %v", test.split, test.got, test.want)
			continue
		}
		for i := range test.want {
			if test.got[i] != test.want[i] {
				t.Errorf("%s timestamps = %v, want %v", test.split, test.got, test.want)
				break
			}
		}
	}
	if want := (connectionSplitCounts{trainingEvents: 2, validationEvents: 4, testEvents: 2}); counts != want {
		t.Errorf("splitConnectionEvents() counts = %+v, want %+v", counts, want)
	}
}

func TestSplitConnectionEventsRejectsOutOfOrderInput(t *testing.T) {
	input := encodeConnectionEventsAt(t, 10, 150, 120)
	var trainingOutput, validationOutput, testOutput bytes.Buffer
	if _, err := splitConnectionEvents(bufio.NewReader(bytes.NewReader(input)), 100, 200, &trainingOutput, &validationOutput, &testOutput); err == nil {
		t.Errorf("splitConnectionEvents() error = nil, want error for out-of-order timestamps")
	}
}

func TestSplitConnectionEventsRejectsValidationEndBeforeTrainEnd(t *testing.T) {
	var trainingOutput, validationOutput, testOutput bytes.Buffer
	if _, err := splitConnectionEvents(bufio.NewReader(bytes.NewReader(nil)), 200, 100, &trainingOutput, &validationOutput, &testOutput); err == nil {
		t.Errorf("splitConnectionEvents() error = nil, want error when validation end is before training end")
	}
}

// generateConnectionDatasetForTest runs GenerateLogs for connection sampling over 6 days,
// split 4 training, 1 validation and 1 test day.
func generateConnectionDatasetForTest(t *testing.T, seed int64) string {
	t.Helper()
	backupFlags(t)
	*startTimeMs = testStartTime.UnixMilli()
	*trainEndTimeMs = testStartTime.Add(4 * 24 * time.Hour).UnixMilli()
	*validationEndTimeMs = testStartTime.Add(5 * 24 * time.Hour).UnixMilli()
	*endTimeMs = testStartTime.Add(6 * 24 * time.Hour).UnixMilli()
	*bucketSizeMinutes = 60

	configs := parseProto(t, "connection_sampling {"+testConnectionConfig+"}", &genpb.QueryTemplateConfigs{})
	outputDir := t.TempDir()
	if err := GenerateLogs(context.Background(), configs, 0, seed, outputDir); err != nil {
		t.Fatalf("GenerateLogs() error = %v", err)
	}
	return outputDir
}

func readFileOrFail(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("Failed to read %q: %v", path, err)
	}
	return data
}

func TestGenerateLogsConnectionSamplingWritesSplits(t *testing.T) {
	outputDir := generateConnectionDatasetForTest(t, 42)

	allEvents := readConnectionLogs(t, readFileOrFail(t, filepath.Join(outputDir, "logs.binproto")))
	trainingEvents := readConnectionLogs(t, readFileOrFail(t, filepath.Join(outputDir, trainingSplitFileName)))
	validationEvents := readConnectionLogs(t, readFileOrFail(t, filepath.Join(outputDir, validationSplitFileName)))
	testEvents := readConnectionLogs(t, readFileOrFail(t, filepath.Join(outputDir, testSplitFileName)))

	if got := len(trainingEvents) + len(validationEvents) + len(testEvents); got != len(allEvents) {
		t.Errorf("split event total = %d, want all %d events", got, len(allEvents))
	}
	for _, event := range trainingEvents {
		if event.GetTimestampMs() >= *trainEndTimeMs {
			t.Fatalf("training event at %d, after training end %d", event.GetTimestampMs(), *trainEndTimeMs)
		}
		// Attackers in the example config are test-only, so training must have no labels.
		if event.GetIsGroundTruthAnomalous() {
			t.Fatalf("training event labeled anomalous: %v", event)
		}
	}
	for _, event := range validationEvents {
		if event.GetTimestampMs() < *trainEndTimeMs || event.GetTimestampMs() >= *validationEndTimeMs {
			t.Fatalf("validation event at %d, outside [%d, %d)", event.GetTimestampMs(), *trainEndTimeMs, *validationEndTimeMs)
		}
	}
	for _, event := range testEvents {
		if event.GetTimestampMs() < *validationEndTimeMs {
			t.Fatalf("test event at %d, before validation end %d", event.GetTimestampMs(), *validationEndTimeMs)
		}
	}
	if len(validationEvents) == 0 || len(testEvents) == 0 {
		t.Errorf("validation events = %d, test events = %d, want both non-empty", len(validationEvents), len(testEvents))
	}
}

func TestGenerateLogsConnectionSamplingIsDeterministicForSeed(t *testing.T) {
	firstOutputDir := generateConnectionDatasetForTest(t, 7)
	secondOutputDir := generateConnectionDatasetForTest(t, 7)
	differentSeedOutputDir := generateConnectionDatasetForTest(t, 8)

	for _, fileName := range []string{"logs.binproto", trainingSplitFileName, validationSplitFileName, testSplitFileName} {
		firstOutput := readFileOrFail(t, filepath.Join(firstOutputDir, fileName))
		secondOutput := readFileOrFail(t, filepath.Join(secondOutputDir, fileName))
		if !bytes.Equal(firstOutput, secondOutput) {
			t.Errorf("%s differs between two runs with the same seed", fileName)
		}
	}
	if bytes.Equal(readFileOrFail(t, filepath.Join(firstOutputDir, "logs.binproto")), readFileOrFail(t, filepath.Join(differentSeedOutputDir, "logs.binproto"))) {
		t.Errorf("logs.binproto is identical for seeds 7 and 8, want different data")
	}
}
