package config

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// redactedKeys never print their value in a change report, only that they
// changed. Snapshot does not carry them today; this holds if it ever does.
var redactedKeys = map[string]bool{
	"consolePassword":   true,
	"sshAuthorizedKeys": true,
}

// ChangedKeys lists the settings that differ between two snapshots, as sorted
// "key=value" strings (JSON names and JSON values, as the controller sent
// them). It backs the "[control] Config applied" line, which used to print
// only the two thresholds and read as "only two keys applied" (#1334, D033).
// A key absent from one side (omitempty zero) compares as absent, so a value
// going to zero shows as "key=<unset>".
func ChangedKeys(before, after ConfigMessage) []string {
	b, a := toMap(before), toMap(after)
	seen := map[string]bool{}
	var out []string
	for _, m := range []map[string]any{a, b} {
		for k := range m {
			if seen[k] || k == "type" {
				continue
			}
			seen[k] = true
			nv, inA := a[k]
			ov := b[k]
			if reflect.DeepEqual(nv, ov) {
				continue
			}
			switch {
			case redactedKeys[k]:
				out = append(out, k+"=<redacted>")
			case !inA:
				out = append(out, k+"=<unset>")
			default:
				enc, _ := json.Marshal(nv)
				out = append(out, fmt.Sprintf("%s=%s", k, enc))
			}
		}
	}
	sort.Strings(out)
	return out
}

// ChangeSummary is the log form of ChangedKeys.
func ChangeSummary(before, after ConfigMessage) string {
	keys := ChangedKeys(before, after)
	if len(keys) == 0 {
		return "no changes"
	}
	return fmt.Sprintf("%d changed: %s", len(keys), strings.Join(keys, " "))
}

func toMap(m ConfigMessage) map[string]any {
	raw, _ := json.Marshal(m)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}
