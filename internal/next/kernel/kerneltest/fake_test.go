package kerneltest

import (
	"encoding/json"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
)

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
