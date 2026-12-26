package engine

import (
	"slices"
	"strconv"

	"github.com/dop251/goja"
)

// HostResult is an optional return envelope for a HostFunc. Only Value is
// delivered to JS. ArrayProperties adds non-enumerable, read-only properties
// to a returned array. SourceWarning describes an incomplete upstream call,
// independently of the JS return value and the output and console budgets.
type HostResult struct {
	Value           any
	ArrayProperties map[string]any
	SourceWarning   *SourceWarning
}

// SourceWarning reports one partial host call. Truncated means that more
// results are known to exist. Otherwise coverage could not be verified.
// Use short, non-sensitive descriptions, never paths or source content.
type SourceWarning struct {
	Source     string `json:"source"`
	Reason     string `json:"reason"`
	Truncated  bool   `json:"truncated"`
	NextOffset int    `json:"next_offset,omitempty"`
	Hint       string `json:"hint"`
}

// Validate the envelope only at the HostFunc boundary. JS maps, request
// inputs and nested values cannot supply receipts. Array properties share
// the value's byte budget and go through the same data-only validation.
func prepareHostResult(value any, limits InputLimits, name string) (preparedValue, *SourceWarning, error) {
	result, wrapped := value.(HostResult)
	if !wrapped {
		pv, err := prepareGoValue(value, limits, false, name+" return")
		return pv, nil, err
	}
	st := newGoPrepState(limits, ErrInvalidInput, false)
	path := rootValuePath(name + " return")
	pv, err := st.prepare(result.Value, 0, path)
	if err != nil {
		return preparedValue{}, nil, err
	}
	if len(result.ArrayProperties) != 0 {
		if pv.kind != kindArray {
			return preparedValue{}, nil, st.fail(ErrUnsupportedType, path, "array properties require an array result")
		}
		props, err := st.prepare(result.ArrayProperties, 0, path)
		if err != nil {
			return preparedValue{}, nil, err
		}
		for _, prop := range props.objVal {
			if _, err := strconv.ParseUint(prop.key, 10, 32); err == nil || prop.key == "length" {
				return preparedValue{}, nil, st.fail(ErrUnsupportedType, path, "array properties cannot replace length or indices")
			}
		}
		pv.objVal = props.objVal
	}
	if result.SourceWarning == nil {
		return pv, nil, nil
	}
	warning := *result.SourceWarning
	if len(warning.Source) > 64 || len(warning.Reason) > 64 || len(warning.Hint) > 512 {
		return preparedValue{}, nil, st.fail(ErrInputSizeExceeded, path, "source warning is too long")
	}
	return pv, &warning, nil
}

// Both paths run on the event loop. Record only validated results delivered
// to the owning scope, never detached work from another turn.
func (r *Runtime) deliverHostResult(vm *goja.Runtime, scope *evalScope, pv preparedValue, warning *SourceWarning) goja.Value {
	value := r.materializeValue(vm, pv, nil, false)
	if scope != nil && warning != nil && !slices.Contains(scope.sourceWarnings, *warning) {
		const maxSourceWarnings = 8
		if len(scope.sourceWarnings) < maxSourceWarnings {
			scope.sourceWarnings = append(scope.sourceWarnings, *warning)
		} else {
			scope.sourceWarningsDropped++
		}
	}
	return value
}
