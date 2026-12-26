package timings

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

type distribution struct {
	N   int   `json:"n"`
	P50 int64 `json:"p50"`
	P90 int64 `json:"p90"`
}

// Nearest rank on whole tasks, including all small calls or both wake beats.
func summarize(values []int64) distribution {
	slices.Sort(values)
	n := len(values)
	return distribution{n, values[(n-1)/2], values[(9*n-1)/10]}
}

func metrics(s Sample) map[string]int64 {
	v := map[string]int64{"elapsed_us": s.ElapsedUS, "rpc_calls": int64(len(s.Calls))}
	if s.Phase != "reuse" {
		v["startup_us"] = s.StartupUS
		v["with_startup_us"] = s.ElapsedUS + s.StartupUS
	}
	for _, m := range s.Calls {
		v["rpc_elapsed_us"] += m.ElapsedUS
		v["sent_bytes"] += m.Sent
		v["received_bytes"] += m.Received
		v["encode_us"] += m.EncodeUS
		v["write_us"] += m.WriteUS
		v["wait_read_us"] += m.WaitReadUS
		v["decode_us"] += m.DecodeUS
		if m.Status != "session_archived" {
			v["executions"]++
		}
		if d := m.Debug; d != nil {
			v["handler_ms"] += d.HandlerMS
			v["lookup_us"] += d.LookupUS
			v["active_us"] += d.ActiveUS
			v["module_calls"] += int64(d.Operations["fs.read"].Calls)
		}
	}
	v["window_reuses"] = v["executions"]
	if s.Phase != "reuse" {
		v["window_reuses"]--
	}
	return v
}

type series map[string]map[string][]int64

func (all series) add(group string, values map[string]int64) {
	if all[group] == nil {
		all[group] = map[string][]int64{}
	}
	for k, v := range values {
		all[group][k] = append(all[group][k], v)
	}
}

func (all series) summary() map[string]map[string]distribution {
	out := map[string]map[string]distribution{}
	for group, columns := range all {
		out[group] = map[string]distribution{}
		for k, values := range columns {
			out[group][k] = summarize(values)
		}
	}
	return out
}

type Report struct {
	Host        *hostRun                           `json:"host,omitempty"`
	Environment map[string]any                     `json:"environment"`
	Unavailable []string                           `json:"unavailable"`
	Checks      []Check                            `json:"checks"`
	Samples     []Sample                           `json:"samples"`
	Summary     map[string]map[string]distribution `json:"summary"`
}

func validate(n, rows int) error {
	if n < 1 || rows < 1 || rows > 25000 {
		return errors.New("require n >= 1 and 1..25000 rows per shard")
	}
	return nil
}

// Run performs n repetitions. Paired runs alternate recorder order to avoid
// consistently charging the first process launch to the same configuration.
func Run(ctx context.Context, binary string, n, rows int, paired bool) (*Report, error) {
	if err := validate(n, rows); err != nil {
		return nil, err
	}
	bin, err := filepath.Abs(binary)
	if err != nil {
		return nil, err
	}
	build, err := buildinfo.ReadFile(bin)
	if err != nil {
		return nil, fmt.Errorf("read doro build info: %w", err)
	}
	// Local builds may omit revision metadata. Identify the measured binary
	// without storing its path, flags or environment.
	f, err := os.Open(bin)
	if err != nil {
		return nil, err
	}
	digest := sha256.New()
	_, err = io.Copy(digest, f)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	env := map[string]any{
		"doro_sha256": fmt.Sprintf("%x", digest.Sum(nil)),
		"clock":       clockName, "debug_tag": false, "os": runtime.GOOS, "arch": runtime.GOARCH, "logical_cpus": runtime.NumCPU(),
		"driver_go": runtime.Version(), "doro_go": build.GoVersion, "protocol": protocol,
		"preset": "coding", "rows_per_shard": rows, "paired": paired,
	}
	for _, setting := range build.Settings {
		switch setting.Key {
		case "vcs.revision", "vcs.modified":
			env[setting.Key] = setting.Value
		case "-tags":
			env["debug_tag"] = slices.Contains(strings.Split(setting.Value, ","), "debug")
		}
	}
	r := &Report{Environment: env, Unavailable: []string{"server_queue", "vm_only", "js_only", "server_encode", "pipe_transit", "external_host_wait"}}
	all := series{}
	for rep := 1; rep <= n; rep++ {
		for index, task := range workloads(rows) {
			modes := []bool{false}
			if paired {
				modes = []bool{rep%2 == 0, rep%2 == 1}
			}
			for _, profile := range modes {
				samples, err := trial(ctx, bin, rows, rep, index, task, profile)
				if err != nil {
					return nil, fmt.Errorf("trial %d %s profile=%t: %w", rep, task.name, profile, err)
				}
				for _, s := range samples {
					all.add(fmt.Sprintf("stdio/%t/%s/%s", profile, s.Task, s.Phase), metrics(s))
				}
				r.Samples = append(r.Samples, samples...)
			}
		}
	}
	// Exercise interruptions and output limits on a separate process.
	for _, profile := range []bool{false, true} {
		if profile && !paired {
			break
		}
		verified, err := checks(ctx, bin, profile)
		if err != nil {
			return nil, fmt.Errorf("checks profile=%t: %w", profile, err)
		}
		r.Checks = append(r.Checks, verified...)
	}
	r.Summary = all.summary()
	return r, nil
}
