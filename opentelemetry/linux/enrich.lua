local default_ns = os.getenv("DB_NAMESPACE") or "default"
local fallback_cluster = os.getenv("DB_CLUSTER") or "unknown"
local db_instance = os.getenv("DB_INSTANCE") or "n/a"
local db_node = os.getenv("HOSTNAME")
if not db_node or db_node == "" then
    local f = io.open("/etc/hostname", "r")
    if f then
        local line = f:read("*l")
        if line then
            db_node = line:match("^%s*(.-)%s*$")
        end
        f:close()
    end
end
db_node = (db_node and db_node ~= "") and db_node or "unknown"

function enrich(tag, timestamp, record)
    local path = record["log_file_path"] or ""
    local db_cluster = string.match(path, "/([^/]+)/alloydbomni/[^/]+/") or fallback_cluster
    record["dbnamespace"] = default_ns
    record["dbcluster"] = db_cluster
    record["dbinstance"] = db_instance
    record["dbnode"] = db_node
    record["log_type"] = tag
    return 1, timestamp, record
end
