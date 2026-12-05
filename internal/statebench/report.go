package statebench

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Report is the whole run as the docs page reads it
// (docs/src/generated/state-bench.json).
type Report struct {
	GeneratedBy string     `json:"generated_by"`
	Date        string     `json:"date"`
	Host        Host       `json:"host"`
	Versions    Versions   `json:"versions"`
	Settings    Settings   `json:"settings"`
	Homes       []Home     `json:"homes"`
	Ops         []OpInfo   `json:"ops"`
	Results     []Result   `json:"results"`
	NotMeasured []Omission `json:"not_measured"`
}

// Host is the machine the figures came from.
type Host struct {
	CPU      string  `json:"cpu"`
	Cores    int     `json:"cores"`
	MemGiB   float64 `json:"memory_gib"`
	Kernel   string  `json:"kernel"`
	GoVer    string  `json:"go"`
	Platform string  `json:"platform"`
}

// Versions are the stores' own versions, read from the running servers.
type Versions struct {
	Postgres   string `json:"postgres"`
	NATSServer string `json:"nats_server"`
	// PostgresSettings are the durability settings the Postgres figures ran
	// under, read from the server.
	PostgresSettings map[string]string `json:"postgres_settings"`
}

// Settings are the knobs one run used.
type Settings struct {
	Iterations int   `json:"iterations"`
	Warmup     int   `json:"warmup"`
	Keys       int   `json:"keys"`
	Batch      int   `json:"batch"`
	ValueSizes []int `json:"value_bytes"`
	MemoryRun  int   `json:"memory_ops_per_sample"`
}

// Result is one operation at one value size in one home.
type Result struct {
	Home       string `json:"home"`
	Op         string `json:"op"`
	ValueBytes int    `json:"value_bytes"`
	// Batch is how many rows or messages one timed call carries; latency is
	// per call and throughput counts the rows.
	Batch int `json:"batch"`
	Summary
	// BytesPerOp is what one row or message wrote, per BytesKind, or nil
	// where the run could not read it.
	BytesPerOp *float64 `json:"bytes_per_op"`
	BytesKind  string   `json:"bytes_kind,omitempty"`
}

// Omission names something the run did not measure, and why.
type Omission struct {
	What string `json:"what"`
	Why  string `json:"why"`
}

// WriteJSON writes r to path, indented, with a trailing newline.
func WriteJSON(path string, r Report) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// ReadHost fingerprints the machine from /proc (Linux); a field it cannot read
// stays empty rather than failing the run.
func ReadHost() Host {
	h := Host{Cores: runtime.NumCPU(), GoVer: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH}
	if v, ok := procField("/proc/cpuinfo", "model name"); ok {
		h.CPU = v
	}
	if v, ok := procField("/proc/meminfo", "MemTotal"); ok {
		kib, err := strconv.ParseFloat(strings.Fields(v)[0], 64)
		if err == nil {
			h.MemGiB = round2(kib / (1024 * 1024))
		}
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		h.Kernel = strings.TrimSpace(string(b))
	}
	return h
}

// procField reads the first "key: value" line named key from a /proc file.
func procField(path, key string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

// diskWrites is this process's bytes sent to the block layer so far
// (/proc/self/io write_bytes, counted when a page is dirtied), which covers
// the embedded NATS servers' store files.
func diskWrites() (int64, error) {
	v, ok := procField("/proc/self/io", "write_bytes")
	if !ok {
		return 0, fmt.Errorf("statebench: /proc/self/io has no write_bytes")
	}
	return strconv.ParseInt(v, 10, 64)
}
