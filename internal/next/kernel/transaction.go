package kernel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"

	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

const KeyPending = "mindspec_pending_submit"

type stagedWrite struct {
	Key      string         `json:"key,omitempty"`
	Kind     string         `json:"kind"`
	From     string         `json:"from,omitempty"`
	To       string         `json:"to,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
	Create   *CreateRecord  `json:"create,omitempty"`
	Upstream string         `json:"upstream,omitempty"`
	Receipt  bool           `json:"receipt,omitempty"`
	Panel    *PanelWrite    `json:"panel,omitempty"`
}
type pendingSubmission struct {
	Identity   string        `json:"identity"`
	Primary    string        `json:"primary"`
	Generation int           `json:"generation"`
	Writes     []stagedWrite `json:"writes"`
}
type writeStage struct {
	source      *Store
	before      map[string]Record
	writes      []stagedWrite
	lastReceipt string
	identity    string
	prepareErr  error
}

func (p *writeStage) metadata(key string, updates map[string]any) {
	receipt := updates[KeyClose] != nil
	if receipt {
		for i, w := range p.writes {
			if w.Key == key && w.Receipt {
				p.writes[i].Metadata = mergedMetadata(w.Metadata, updates)
				return
			}
		}
	}
	p.writes = append(p.writes, stagedWrite{Kind: "metadata", Key: key, Metadata: updates, Receipt: receipt})
}

// ReceiptLast keeps the named submission's receipt after all related writes.
func (s *Store) ReceiptLast(key string) {
	if s.stage != nil {
		s.stage.lastReceipt = key
	}
}
func (s *Store) submissionIdentity(identity string) {
	if s.stage != nil {
		s.stage.identity = identity
	}
}

func (w stagedWrite) apply(dst *Store) error {
	switch w.Kind {
	case "panel":
		return applyWrite(dst, Write{Kind: "panel", Panel: w.Panel})
	case "create":
		_, err := dst.create(*w.Create)
		return err
	case "metadata":
		if len(w.Metadata) == 0 {
			return nil
		}
		return dst.WriteMetadata(w.Key, w.Metadata)
	case "link":
		return dst.AddLink(w.Key, w.Upstream)
	case "status":
		r, err := dst.Lookup(w.Key)
		if err != nil {
			return err
		}
		if r == nil {
			return fmt.Errorf("write target is absent")
		}
		if w.From != w.To && r.Status == w.To {
			if len(w.Metadata) > 0 {
				return dst.WriteMetadata(w.Key, w.Metadata)
			}
			return nil
		}
		return dst.SetStatusMetadataIf(w.Key, w.From, w.To, w.Metadata)
	}
	return fmt.Errorf("unknown stored write kind")
}

// Stage prepares writes in memory. It performs no tracker writes.
func (s *Store) Stage() (*Store, error) {
	if s.stage != nil {
		return s, nil
	}
	rows, err := s.All()
	if err != nil {
		return nil, err
	}
	var prepareErr error
	if s.metadataDir == "" {
		s.metadataDir, prepareErr = KernelTempDir(s.Root)
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	copy := *s
	copy.keyed = maps.Clone(s.keyed)
	copy.index = nil
	if err := json.Unmarshal(data, &copy.index); err != nil {
		return nil, err
	}
	copy.stage = &writeStage{source: s, before: map[string]Record{}, prepareErr: prepareErr}
	for _, r := range rows {
		copy.stage.before[r.Key()] = r
	}
	return &copy, nil
}

// CheckUnchanged compares keyed records with the inputs used before the lock.
// Call it only while the phase lock is held.
func (s *Store) CheckUnchanged(keys ...string) error {
	seen := map[string]bool{}
	for _, key := range keys {
		r, err := s.Lookup(key)
		if err != nil {
			return err
		}
		if r == nil || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		if err := validRecordID(r.ID); err != nil {
			return err
		}
		out, err := s.Run("show", r.ID, "--json")
		if err != nil {
			return err
		}
		var rows []Record
		if err := json.Unmarshal(out, &rows); err != nil {
			return err
		}
		if len(rows) != 1 {
			return ErrCASMismatch
		}
		if !sameRecord(*r, rows[0]) {
			return ErrCASMismatch
		}
	}
	return nil
}

// sameRecord ignores ordering and the two dependency wire shapes.
func sameRecord(a, b Record) bool {
	normalize := func(r Record) []byte {
		r.Labels = append([]string{}, r.Labels...)
		sort.Strings(r.Labels)
		deps := map[string]Dependency{}
		for _, d := range r.Dependencies {
			if d.DependsOnID != "" {
				d.ID = d.DependsOnID
			}
			d.DependsOnID = ""
			if d.Type == "parent-child" {
				r.Parent = d.ID
				continue
			}
			deps[d.ID+"/"+d.Type] = d
		}
		r.Dependencies = []Dependency{}
		for _, d := range deps {
			r.Dependencies = append(r.Dependencies, d)
		}
		sort.Slice(r.Dependencies, func(i, j int) bool {
			a, b := r.Dependencies[i], r.Dependencies[j]
			return a.ID+"/"+a.Type < b.ID+"/"+b.Type
		})
		data, _ := json.Marshal(r)
		var value any
		_ = json.Unmarshal(data, &value)
		data, _ = json.Marshal(value)
		return data
	}
	return bytes.Equal(normalize(a), normalize(b))
}

// Commit rechecks write targets, then writes receipts last.
func (s *Store) Commit() error {
	// Check submission authority even when the plan has no new writes.
	if s.stage == nil || len(s.stage.writes) == 0 && s.submitCheck == nil && s.submitStore == nil {
		return nil
	}
	p := s.stage
	if p.prepareErr != nil {
		return p.prepareErr
	}
	hasPrimaryReceipt := false
	for _, w := range p.writes {
		hasPrimaryReceipt = hasPrimaryReceipt || (w.Key == p.lastReceipt && w.Receipt)
	}
	if !hasPrimaryReceipt {
		p.identity = ""
	}
	plan := pendingSubmission{Identity: p.identity, Primary: p.lastReceipt}
	if primary, ok := p.before[p.lastReceipt]; ok {
		lease, _, err := Decode[LeaseRecord](primary.Metadata, KeyLease)
		if err != nil {
			return err
		}
		plan.Generation = lease.Generation
	}
	initial := map[string]any{}
	for _, group := range []int{0, 1, 2} {
		for _, w := range p.writes {
			want := 0
			if w.Receipt {
				want = 1
				if w.Key == p.lastReceipt {
					want = 2
				}
			}
			if want != group {
				continue
			}
			// Store the record once, beside the continuation, before any dependent write.
			if p.identity != "" && w.Key == p.lastReceipt && w.Metadata[KeyRecord] != nil {
				initial[KeyRecord] = w.Metadata[KeyRecord]
				w.Metadata = mergedMetadata(nil, w.Metadata)
				delete(w.Metadata, KeyRecord)
			}
			if p.identity != "" && w.Key == p.lastReceipt && w.Metadata[KeyAnswer] != nil {
				initial[KeyAnswer] = w.Metadata[KeyAnswer]
			}
			if p.identity != "" && w.Receipt && w.Key == p.lastReceipt {
				w.Metadata = mergedMetadata(w.Metadata, Metadata(KeyPending, nil))
			}
			plan.Writes = append(plan.Writes, w)
		}
	}
	if p.identity != "" {
		initial[KeyPending] = plan
		primary, err := p.source.Lookup(p.lastReceipt)
		if err != nil {
			return err
		}
		if primary == nil {
			return fmt.Errorf("submission target is absent")
		}
		if _, err := CheckMetadataSize(primary.Key(), mergedMetadata(primary.Metadata, initial)); err != nil {
			return err
		}
	}
	return p.source.commitPlan(plan, initial)
}

func (s *Store) commitPlan(plan pendingSubmission, initial map[string]any) error {
	return phase.WithPhaseLock(s.Root, func() error {
		keys := map[string]bool{}
		for _, key := range s.submitKeys {
			keys[key] = true
		}
		for _, w := range plan.Writes {
			if w.Key != "" {
				keys[w.Key] = true
			}
		}
		ordered := make([]string, 0, len(keys))
		for key := range keys {
			ordered = append(ordered, key)
		}
		sort.Strings(ordered)
		if err := s.CheckUnchanged(ordered...); err != nil {
			if !errors.Is(err, ErrCASMismatch) {
				return err
			}
			return fmt.Errorf("store changed before the write: %w\nrecovery: rerun the same command", err)
		}
		if s.submitCheck != nil {
			if err := s.submitCheck(); err != nil {
				return err
			}
		}
		if s.submitStore != nil {
			if err := s.submitStore(); err != nil {
				return err
			}
		}
		// Refuse invalid or read-only panel destinations before tracker writes.
		for _, w := range plan.Writes {
			if w.Kind != "panel" || w.Panel == nil {
				continue
			}
			if err := panel.CheckRecords(w.Panel.Dir, w.Panel.Records...); err != nil {
				return pathFailure(err, "cannot append verify dispositions: ", "restore the panel ledger, then retry submit")
			}
			for _, target := range []string{filepath.Join(w.Panel.Dir, "dispositions.jsonl"), w.Panel.Dir} {
				if info, err := os.Stat(target); err == nil && info.Mode().Perm()&0222 == 0 {
					if target == w.Panel.Dir {
						return pathFailure(os.ErrPermission, "cannot write verify panel snapshot: ", "restore the panel directory, then retry submit")
					}
					return pathFailure(os.ErrPermission, "cannot append verify dispositions: ", "restore the panel ledger, then retry submit")
				}
			}
		}
		if len(initial) > 0 {
			if err := s.WriteMetadata(plan.Primary, initial); err != nil {
				return err
			}
		}
		for _, w := range plan.Writes {
			err := w.apply(s)
			if errors.Is(err, ErrCASMismatch) && w.Kind != "create" {
				// Retry the same guarded write. Do not adopt a changed input.
				err = w.apply(s)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}
