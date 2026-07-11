package xstation

import (
	"encoding/json"
	"testing"
)

func TestIDString(t *testing.T) {
	cases := map[string]struct {
		value any
		want  string
	}{
		"float from CoreAPI": {value: float64(895632181), want: "895632181"},
		"small float":        {value: float64(5), want: "5"},
		"json number":        {value: json.Number("895632181"), want: "895632181"},
		"already string":     {value: "895632181", want: "895632181"},
		"nil":                {value: nil, want: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := idString(tc.value); got != tc.want {
				t.Fatalf("idString(%v) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}
