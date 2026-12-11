package kernel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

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
}
type pendingSubmission struct {
	Identity string        `json:"identity"`
	Primary  string        `json:"primary"`
	Writes   []stagedWrite `json:"writes"`
}
type writeStage struct {
	source      *Store
	before      map[string]Record
	writes      []stagedWrite
	lastReceipt string
	identity    string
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
	case "create":
		_, err := dst.Create(*w.Create)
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
	if s.metadataDir == "" {
		s.metadataDir, err = KernelTempDir(s.Root)
		if err != nil {
			return nil, err
		}
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	copy := *s
	copy.index = nil
	if err := json.Unmarshal(data, &copy.index); err != nil {
		return nil, err
	}
	copy.stage = &writeStage{source: s, before: map[string]Record{}}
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
		want, _ := json.Marshal(r)
		have, _ := json.Marshal(rows[0])
		if !bytes.Equal(want, have) {
			return ErrCASMismatch
		}
	}
	return nil
}

// Commit rechecks only existing write targets, then writes receipts last.
func (s *Store) Commit() error {
	if s.stage == nil || len(s.stage.writes) == 0 {
		return nil
	}
	p := s.stage
	plan := pendingSubmission{Identity: p.identity, Primary: p.lastReceipt}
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
			return fmt.Errorf("store changed before the write: %w\nrecovery: rerun the same command", err)
		}
		if len(initial) > 0 {
			if err := s.WriteMetadata(plan.Primary, initial); err != nil {
				return err
			}
		}
		for _, w := range plan.Writes {
			err := w.apply(s)
			if errors.Is(err, ErrCASMismatch) {
				if err = s.CheckUnchanged(w.Key); err != nil {
					return err
				}
				err = w.apply(s)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}
