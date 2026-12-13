package kerneltest

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
)

type ExitError int

func (e ExitError) Error() string { return fmt.Sprintf("bd exited %d", e) }
func (e ExitError) ExitCode() int { return int(e) }

// FakeBD models the local store and records argv. Hook can inject write faults.
type FakeBD struct {
	Records        map[string]kernel.Record
	Calls          [][]string
	MetadataWrites map[int]map[string]any
	ReadIDs        map[int][]string
	Hook           func([]string) error
	next           int
	RealShapes     bool
	FailWrite      int
	Writes         int
}

func (f *FakeBD) blockedBy(r kernel.Record) []string {
	var open []string
	for _, d := range r.Dependencies {
		up := d.ID
		if d.DependsOnID != "" {
			up = d.DependsOnID
		}
		if d.Type == "blocks" {
			if u, ok := f.Records[up]; ok && u.Status != "closed" {
				open = append(open, up)
			}
		}
	}
	return open
}

func NewFakeBD() *FakeBD { return &FakeBD{Records: map[string]kernel.Record{}} }
func (f *FakeBD) Run(args ...string) ([]byte, error) {
	f.Calls = append(f.Calls, append([]string{}, args...))
	callIndex := len(f.Calls) - 1
	if len(f.Calls) == 1 {
		f.MetadataWrites = map[int]map[string]any{}
		f.ReadIDs = map[int][]string{}
	}
	if IsWrite(args) {
		f.Writes++
		if f.FailWrite > 0 && f.Writes == f.FailWrite {
			return nil, fmt.Errorf("injected write failure %d", f.Writes)
		}
	}
	if f.Hook != nil {
		if err := f.Hook(args); err != nil {
			return nil, err
		}
	}
	value := func(flag string) string {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	metadataBytes := func(m string) ([]byte, error) {
		if strings.HasPrefix(m, "@") {
			return os.ReadFile(strings.TrimPrefix(m, "@"))
		}
		return []byte(m), nil
	}
	switch args[0] {
	case "list", "ready":
		records := []kernel.Record{}
	recordsLoop:
		for _, r := range f.Records {
			if args[0] == "ready" && (r.Status != "open" || r.Type != "task" || len(f.blockedBy(r)) != 0) {
				continue
			}
			for i, arg := range args {
				if arg == "--label" && i+1 < len(args) && !slices.Contains(r.Labels, args[i+1]) {
					continue recordsLoop
				}
			}
			if typ := value("--type"); typ != "" && r.Type != typ {
				continue
			}
			if status := value("--status"); status != "" && !slices.Contains(strings.Split(status, ","), r.Status) {
				continue
			}
			if p := value("--parent"); p != "" && r.Parent != p {
				continue
			}
			records = append(records, r)
		}
		sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
		for _, r := range records {
			f.ReadIDs[callIndex] = append(f.ReadIDs[callIndex], r.ID)
		}
		if f.RealShapes {
			return f.realShapes(records, false)
		}
		return json.Marshal(records)
	case "show":
		r, ok := f.Records[args[1]]
		if !ok {
			return nil, ExitError(1)
		}
		f.ReadIDs[callIndex] = []string{r.ID}
		if f.RealShapes {
			return f.realShapes([]kernel.Record{r}, true)
		}
		return json.Marshal([]kernel.Record{r})
	case "create":
		id := value("--id")
		if id == "" {
			f.next++
			id = "test-" + strconv.Itoa(f.next)
			if parent := value("--parent"); parent != "" {
				for n := 1; ; n++ {
					candidate := parent + "." + strconv.Itoa(n)
					if _, exists := f.Records[candidate]; !exists {
						id = candidate
						break
					}
				}
			}
		}
		if _, ok := f.Records[id]; ok {
			return nil, ExitError(1)
		}
		title := value("--title")
		if title == "" && len(args) > 1 && !strings.HasPrefix(args[1], "--") {
			title = args[1]
		}
		typ := value("--type")
		for _, arg := range args {
			if strings.HasPrefix(arg, "--type=") {
				typ = strings.TrimPrefix(arg, "--type=")
			}
		}
		r := kernel.Record{ID: id, Parent: value("--parent"), Title: title, Description: value("--description"), Design: value("--design"), Type: typ, Status: "open", Metadata: map[string]any{}}
		if m := value("--metadata"); m != "" {
			data, err := metadataBytes(m)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(data, &r.Metadata); err != nil {
				return nil, err
			}
			f.MetadataWrites[callIndex] = maps.Clone(r.Metadata)
		}
		if labels := value("--labels"); labels != "" {
			r.Labels = strings.Split(labels, ",")
		}
		if !slices.Contains(args, "--no-inherit-labels") {
			for _, label := range f.Records[r.Parent].Labels {
				if !slices.Contains(r.Labels, label) {
					r.Labels = append(r.Labels, label)
				}
			}
		}
		f.Records[id] = r
		return json.Marshal(r)
	case "update":
		r, ok := f.Records[args[1]]
		if !ok {
			return nil, ExitError(1)
		}
		if expected := value("--if-status"); expected != "" && r.Status != expected {
			return nil, ExitError(13)
		}
		if design := value("--design"); slices.Contains(args, "--design") {
			r.Design = design
		}
		if title := value("--title"); title != "" {
			r.Title = title
		}
		for i, arg := range args {
			if arg == "--add-label" && i+1 < len(args) && !slices.Contains(r.Labels, args[i+1]) {
				r.Labels = append(r.Labels, args[i+1])
			}
		}
		if typ := value("--type"); typ != "" {
			r.Type = typ
		}
		if status := value("--status"); status != "" {
			if status == "closed" && r.Status != "closed" {
				if open := f.blockedBy(r); len(open) > 0 {
					return nil, fmt.Errorf("cannot close blocked issue: %s is blocked by %v", r.ID, open)
				}
			}
			r.Status = status
		}
		for _, arg := range args {
			if arg == "--claim" {
				r.Status = "in_progress"
			}
		}
		if m := value("--metadata"); m != "" {
			data, err := metadataBytes(m)
			if err != nil {
				return nil, err
			}
			r.Metadata = map[string]any{}
			if err := json.Unmarshal(data, &r.Metadata); err != nil {
				return nil, err
			}
			f.MetadataWrites[callIndex] = maps.Clone(r.Metadata)
		}
		for i, arg := range args {
			if arg != "--set-metadata" {
				continue
			}
			if slices.Contains(args, "--metadata") {
				return nil, fmt.Errorf("cannot combine --metadata with --set-metadata")
			}
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--set-metadata needs key=value")
			}
			key, text, ok := strings.Cut(args[i+1], "=")
			if !ok || key == "" {
				return nil, fmt.Errorf("invalid --set-metadata: expected key=value")
			}
			if r.Metadata == nil {
				r.Metadata = map[string]any{}
			} else {
				r.Metadata = maps.Clone(r.Metadata)
			}
			// bd infers null, booleans and numbers; all other values are strings.
			var value any = text
			var decoded any
			if json.Unmarshal([]byte(text), &decoded) == nil {
				switch decoded.(type) {
				case nil, bool, float64:
					value = decoded
				}
			}
			r.Metadata[key] = value
			f.MetadataWrites[callIndex] = maps.Clone(r.Metadata)
		}

		f.Records[r.ID] = r
		return json.Marshal(r)
	case "close":
		r, ok := f.Records[args[1]]
		if !ok {
			return nil, ExitError(1)
		}
		if !slices.Contains(args, "--force") {
			if open := f.blockedBy(r); len(open) > 0 {
				return nil, fmt.Errorf("cannot close blocked issue: %s is blocked by %v (use --force to override)", r.ID, open)
			}
			for _, child := range f.Records {
				if child.Parent == r.ID && child.Status != "closed" {
					return nil, fmt.Errorf("open child %s", child.ID)
				}
			}
		}
		r.Status = "closed"
		f.Records[r.ID] = r
		return json.Marshal(r)
	case "dep":
		if args[1] == "list" {
			r, ok := f.Records[args[2]]
			if !ok {
				return nil, ExitError(1)
			}
			return json.Marshal(r.Dependencies)
		}
		if args[1] != "add" {
			return nil, fmt.Errorf("unsupported dependency operation")
		}
		r, ok := f.Records[args[2]]
		if !ok {
			return nil, ExitError(1)
		}
		for _, d := range r.Dependencies {
			if d.ID == args[3] && d.Type == value("--type") {
				return []byte(`{}`), nil
			}
		}
		r.Dependencies = append(r.Dependencies, kernel.Dependency{ID: args[3], Type: value("--type")})
		f.Records[r.ID] = r
		return []byte(`{}`), nil
	}
	return nil, fmt.Errorf("unsupported fake bd command %v", args)
}

// IsWrite classifies calls that change tracker records.
func IsWrite(args []string) bool {
	if len(args) == 0 {
		return false
	}
	return args[0] == "create" || args[0] == "update" || args[0] == "close" || (args[0] == "dep" && len(args) > 1 && args[1] == "add")
}

// realShapes emits the distinct dependency forms returned by list and show.
func (f *FakeBD) realShapes(records []kernel.Record, show bool) ([]byte, error) {
	data, err := json.Marshal(records)
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, err
	}
	for i, r := range records {
		deps := []map[string]any{}
		for _, d := range r.Dependencies {
			id := d.ID
			if d.DependsOnID != "" {
				id = d.DependsOnID
			}
			if show {
				deps = append(deps, map[string]any{"id": id, "dependency_type": d.Type, "issue_type": f.Records[id].Type})
			} else {
				deps = append(deps, map[string]any{"issue_id": r.ID, "depends_on_id": id, "type": d.Type})
			}
		}
		if show && r.Parent != "" {
			deps = append(deps, map[string]any{"id": r.Parent, "dependency_type": "parent-child", "title": f.Records[r.Parent].Title})
		}
		rows[i]["dependencies"] = deps
	}
	return json.Marshal(rows)
}
