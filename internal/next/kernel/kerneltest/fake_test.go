package kerneltest

import (
	"encoding/json"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
)

func TestS135FakeMetadataReplacement(t *testing.T) {
	f := NewFakeBD()
	f.Records["test-1"] = kernel.Record{ID: "test-1", Status: "closed", Metadata: map[string]any{"old": true}}
	_, err := f.Run("update", "test-1", "--status", "open", "--if-status", "closed", "--metadata", `{"audit":"kept"}`)
	if err != nil {
		t.Fatal(err)
	}
	r := f.Records["test-1"]
	if r.Status != "open" || len(r.Metadata) != 1 || r.Metadata["audit"] != "kept" {
		t.Fatalf("metadata update did not replace the old map: %+v", r)
	}
}

func TestS135FakeLabelFilter(t *testing.T) {
	f := NewFakeBD()
	for _, label := range []string{"spec:001-x", "spec:001-xy", "mindspec"} {
		f.Records[label] = kernel.Record{ID: label, Labels: []string{label}}
	}
	data, err := f.Run("list", "--label", "spec:001-x", "--all", "--json", "-n", "0")
	if err != nil {
		t.Fatal(err)
	}
	var records []kernel.Record
	if err := json.Unmarshal(data, &records); err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ID != "spec:001-x" {
		t.Fatalf("label filter returned %s", data)
	}
}

func TestS135FakeSetMetadata(t *testing.T) {
	f := NewFakeBD()
	f.Records["test-1"] = kernel.Record{ID: "test-1", Metadata: map[string]any{"kept": true, "fork": "old"}}
	_, err := f.Run("update", "test-1", "--set-metadata", "fork=abc123", "--set-metadata", "count=2", "--set-metadata", "flag=false", "--set-metadata", "empty=null", "--set-metadata", `object={"a":1}`, "--set-metadata", "fork=last")
	if err != nil {
		t.Fatal(err)
	}
	got := f.Records["test-1"].Metadata
	if len(got) != 6 || got["kept"] != true || got["fork"] != "last" || got["count"] != float64(2) || got["flag"] != false || got["empty"] != nil || got["object"] != `{"a":1}` {
		t.Fatalf("wrong incremental metadata semantics: %+v", got)
	}
	for _, args := range [][]string{{"--set-metadata", "missing"}, {"--set-metadata", "=value"}, {"--metadata", "{}", "--set-metadata", "x=y"}} {
		_, err := f.Run(append([]string{"update", "test-1"}, args...)...)
		if err == nil {
			t.Fatalf("accepted invalid edit %q", args)
		}
		if f.Records["test-1"].Metadata["kept"] != true {
			t.Fatal("failed edit changed metadata")
		}
	}
}
