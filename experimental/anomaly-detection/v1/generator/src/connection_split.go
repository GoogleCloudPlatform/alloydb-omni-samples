package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/encoding/protodelim"

	genpb "github.com/GoogleCloudPlatform/alloydb-omni-samples/experimental/anomaly-detection/v1/generator/proto"
)

// Files written next to logs.binproto by splitConnectionEventsFile.
const (
	trainingSplitFileName   = "train.binproto"
	validationSplitFileName = "validation.binproto"
	testSplitFileName       = "test.binproto"
)

// connectionSplitCounts is the number of events written to each split.
type connectionSplitCounts struct {
	trainingEvents   int
	validationEvents int
	testEvents       int
}

// splitConnectionEvents copies length-delimited ConnectionEvent records into three writers by time:
// before trainEndMs to training, before validationEndMs to validation, and the rest to test.
// Records keep their input order, and an out-of-order timestamp is an error, so no split ever
// contains an event from a later period than the next split.
func splitConnectionEvents(reader *bufio.Reader, trainEndMs, validationEndMs int64, trainingWriter, validationWriter, testWriter io.Writer) (connectionSplitCounts, error) {
	var counts connectionSplitCounts
	if validationEndMs < trainEndMs {
		return counts, fmt.Errorf("validation end (%d) must not be before training end (%d)", validationEndMs, trainEndMs)
	}

	var previousTimestampMs int64
	for eventIndex := 0; ; eventIndex++ {
		event := &genpb.ConnectionEvent{}
		err := protodelim.UnmarshalFrom(reader, event)
		if errors.Is(err, io.EOF) {
			return counts, nil
		}
		if err != nil {
			return counts, fmt.Errorf("failed to read connection event %d: %w", eventIndex, err)
		}
		timestampMs := event.GetTimestampMs()
		if eventIndex > 0 && timestampMs < previousTimestampMs {
			return counts, fmt.Errorf("connection event %d at %d is before the previous event at %d; input must be in time order", eventIndex, timestampMs, previousTimestampMs)
		}
		previousTimestampMs = timestampMs

		splitWriter := testWriter
		switch {
		case timestampMs < trainEndMs:
			splitWriter = trainingWriter
			counts.trainingEvents++
		case timestampMs < validationEndMs:
			splitWriter = validationWriter
			counts.validationEvents++
		default:
			counts.testEvents++
		}
		if _, err := protodelim.MarshalTo(splitWriter, event); err != nil {
			return counts, fmt.Errorf("failed to write connection event %d: %w", eventIndex, err)
		}
	}
}

// splitConnectionEventsFile splits inputPath into train.binproto, validation.binproto and
// test.binproto in outputDir.
func splitConnectionEventsFile(inputPath, outputDir string, trainEndMs, validationEndMs int64) (counts connectionSplitCounts, err error) {
	inputFile, err := os.Open(inputPath)
	if err != nil {
		return counts, fmt.Errorf("failed to open %q: %w", inputPath, err)
	}
	defer inputFile.Close()

	var splitWriters []*bufio.Writer
	for _, fileName := range []string{trainingSplitFileName, validationSplitFileName, testSplitFileName} {
		splitFile, createErr := os.Create(filepath.Join(outputDir, fileName))
		if createErr != nil {
			return counts, fmt.Errorf("failed to create split file: %w", createErr)
		}
		defer func() {
			if closeErr := splitFile.Close(); err == nil && closeErr != nil {
				err = fmt.Errorf("failed to close %q: %w", splitFile.Name(), closeErr)
			}
		}()
		splitWriters = append(splitWriters, bufio.NewWriter(splitFile))
	}

	counts, err = splitConnectionEvents(bufio.NewReader(inputFile), trainEndMs, validationEndMs, splitWriters[0], splitWriters[1], splitWriters[2])
	if err != nil {
		return counts, err
	}
	for _, splitWriter := range splitWriters {
		if err := splitWriter.Flush(); err != nil {
			return counts, fmt.Errorf("failed to write split file: %w", err)
		}
	}
	return counts, nil
}
