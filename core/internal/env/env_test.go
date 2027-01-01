package env

import (
	"maps"
	"runtime"
	"strings"
	"testing"
)

func TestExpandDoesNotRecursivelyAmplifyReferences(t *testing.T) {
	values := Var{
		"A": "${B}${B}",
		"B": "${A}${A}",
	}
	got := expand("${A}", values)
	if got != values["A"] {
		t.Fatalf("expand() = %q, want one-pass value %q", got, values["A"])
	}
	if len(got) > len(values["A"]) {
		t.Fatalf("expand recursively amplified output to %d bytes", len(got))
	}
}

func TestExpandLargeValueIsLinear(t *testing.T) {
	value := strings.Repeat("x", 1<<20)
	got := expand("prefix-${VALUE}-suffix", Var{"VALUE": value})
	if len(got) != len(value)+len("prefix--suffix") {
		t.Fatalf("unexpected expanded length: %d", len(got))
	}
}

// Names differ only by case on Windows but are one variable there.
func TestMergeFollowsNameCaseOfOS(t *testing.T) {
	for i := 0; i < 50; i++ {
		e := New().WithSet("Provisr_Case", "global")
		got := map[string]string{}
		for _, kv := range e.Merge([]string{"PROVISR_CASE=process", "REF=${provisr_case}"}) {
			k, v, _ := strings.Cut(kv, "=")
			if strings.EqualFold(k, "provisr_case") || k == "REF" {
				got[k] = v
			}
		}
		want := map[string]string{"Provisr_Case": "global", "PROVISR_CASE": "process", "REF": "${provisr_case}"}
		if runtime.GOOS == "windows" {
			want = map[string]string{"PROVISR_CASE": "process", "REF": "process"}
		}
		if !maps.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
