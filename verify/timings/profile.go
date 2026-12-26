package timings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/klarkxy/doro/internal/debuglog"
)

type observation struct {
	HandlerMS int64 `json:"handler_ms"`
	*debuglog.Profile
}

// #148 leaves call_id empty for MCP. Put only the short synthetic RPC ID in
// inputs so it always fits the preview. Never pair by timestamp or log order.
func trace(id string) map[string]any { return map[string]any{"timing_id": id} }

func join(src io.Reader, pid int, calls map[string]*Call) error {
	d := json.NewDecoder(src)
	for {
		// Project only the fields needed to verify and measure this fixture.
		var row struct {
			PID       int               `json:"pid"`
			Mode      string            `json:"mode"`
			SessionID string            `json:"session_id"`
			Inputs    string            `json:"inputs_preview"`
			Status    string            `json:"status"`
			Duration  *int64            `json:"duration_ms"`
			Profile   *debuglog.Profile `json:"profile"`
		}
		err := d.Decode(&row)
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("invalid debug record")
		}
		var key struct {
			ID string `json:"timing_id"`
		}
		if json.Unmarshal([]byte(row.Inputs), &key) != nil {
			return errors.New("missing debug timing ID")
		}
		m := calls[key.ID]
		if m == nil || m.Debug != nil || row.PID != pid || row.Mode != "mcp" ||
			row.SessionID != m.sessionID || row.Status != m.Status {
			return errors.New("unmatched or duplicate debug record")
		}
		if row.Profile == nil || row.Duration == nil || *row.Duration < 0 ||
			row.Profile.ActiveUS < 0 || row.Profile.LookupUS < 0 ||
			row.Profile.ActiveUS/1000 > *row.Duration || row.Profile.LookupUS/1000 > *row.Duration {
			return fmt.Errorf("%s: missing or invalid profile", m.ID)
		}
		for name := range row.Profile.Operations {
			switch name {
			case "fs.read", "fs.write", "fs.list":
			default:
				return errors.New("unexpected debug operation")
			}
		}
		m.Debug = &observation{*row.Duration, row.Profile}
	}
	for id, m := range calls {
		if m.Debug == nil {
			return fmt.Errorf("%s: debug record missing", id)
		}
	}
	return nil
}
