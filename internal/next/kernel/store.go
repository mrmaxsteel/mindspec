package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

type Runner func(...string) ([]byte, error)
type Dependency struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	DependsOnID string `json:"depends_on_id,omitempty"`
}

// UnmarshalJSON accepts the list and show dependency shapes.
func (d *Dependency) UnmarshalJSON(data []byte) error {
	type wire Dependency
	var value struct {
		wire
		DependencyType string `json:"dependency_type"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*d = Dependency(value.wire)
	if d.DependsOnID != "" {
		d.ID = d.DependsOnID
	}
	if value.DependencyType != "" {
		d.Type = value.DependencyType
	}
	d.DependsOnID = ""
	return nil
}

type Record struct {
	ID           string         `json:"id"`
	Parent       string         `json:"parent,omitempty"`
	Title        string         `json:"title"`
	Description  string         `json:"description,omitempty"`
	Design       string         `json:"design,omitempty"`
	Type         string         `json:"issue_type"`
	Status       string         `json:"status"`
	Labels       []string       `json:"labels,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	Dependencies []Dependency   `json:"dependencies,omitempty"`
}

func (r Record) Key() string {
	if key, ok := r.Metadata[KeyID].(string); ok {
		return key
	}
	return r.ID
}
func (r Record) Tuple() (Tuple, bool, error) { return Decode[Tuple](r.Metadata, KeyTuple) }

type Store struct {
	CompletionChecker CompletionCheckRunner
	Root              string
	configRoot        string
	Epic              string
	Run               Runner
	NativeIDs         bool
	Spec              string
	index             []Record
	loaded            bool
	keyed             map[string]*Record
	stage             *writeStage
	metadataDir       string
	submitCheck       func() error
	submitStore       func() error
	submitKeys        []string
	submitView        *panel.PreparedSubmission
}

func NewStore(root, epic string, run Runner) *Store {
	// Config may come from a linked checkout. Tracker access and all writers
	// share the main checkout and its phase lock.
	configRoot := root
	root = workspace.MainWorktreeRoot(root)
	if run == nil {
		run = func(args ...string) ([]byte, error) { return bead.RunBDAt(root, args...) }
	}
	invoke := run
	run = func(args ...string) ([]byte, error) {
		event := "bd:" + args[0]
		if args[0] == "list" && len(args) == 9 && args[3] == "--label" && strings.HasPrefix(args[4], identityLabelPrefix) {
			event = "bd:key-read"
		}
		phase.ObserveOperation(event)
		return invoke(args...)
	}
	return &Store{Root: root, configRoot: configRoot, Epic: epic, Run: run, NativeIDs: NativeIDs}
}

func (s *Store) All() ([]Record, error) { return s.all(true, false) }

// ResolvedEpicRecords needs an epic proved unique for this spec.
func (s *Store) ResolvedEpicRecords() ([]Record, error) { return s.all(true, true) }

// EnrolmentRecords reads the scoped snapshot before initial epic labelling.
// The enrolment writer resolves its epic first and labels it after its gates.
func (s *Store) EnrolmentRecords() ([]Record, error) { return s.all(false, false) }

func (s *Store) all(checkMissing, uniqueEpic bool) ([]Record, error) {
	if s.loaded {
		if s.stage != nil {
			for _, r := range s.stage.source.index {
				before, exists := s.stage.before[r.Key()]
				if exists && sameRecord(before, r) {
					continue
				}
				for _, w := range s.stage.writes {
					if w.Key == r.Key() {
						return nil, ErrCASMismatch
					}
				}
				s.put(r)
				s.stage.before[r.Key()] = r
			}
		}
		return s.index, nil
	}
	if s.Spec == "" && s.Epic != "" {
		epic, err := s.ReadKey(s.Epic)
		if err != nil {
			return nil, err
		}
		if epic != nil {
			s.Spec, _ = epic.Metadata["spec_id"].(string)
		}
	}
	if s.Spec == "" {
		return nil, termsafe.NewFailure("select a spec before reading the store", "rerun with --spec <id>")
	}
	records, err := s.list("list", "--label", "spec:"+s.Spec, "--all", "--json", "-n", "0")
	if err != nil {
		return nil, err
	}
	if s.keyed == nil {
		s.keyed = map[string]*Record{}
	}
	s.index = nil
	for _, r := range records {
		if r.Type == "epic" {
			id, err := phase.ResolveSpec(phase.EpicInfo{ID: r.ID, Title: r.Title, Metadata: r.Metadata})
			if err != nil || id != s.Spec {
				continue
			}
		}
		s.Remember(r)
	}
	if checkMissing {
		if err := s.checkMissingEpic(uniqueEpic); err != nil {
			return nil, err
		}
	}
	s.loaded = true
	return s.index, nil
}

// Discover reads closed records only when non-closed witnesses cannot decide enrolment.
func (s *Store) Discover() ([]Record, error) {
	statuses := []string{}
	for _, status := range append(bead.AllStatuses(s.Root), "deferred") {
		if status != "closed" && !slices.Contains(statuses, status) {
			statuses = append(statuses, status)
		}
	}
	rows, err := s.list("list", "--status", strings.Join(statuses, ","), "--json", "-n", "0")
	if err != nil {
		return nil, err
	}
	if needed, err := s.needsClosedWitnesses(rows); err != nil {
		return nil, err
	} else if needed {
		closed, err := s.list("list", "--status", "closed", "--json", "-n", "0")
		if err != nil {
			return nil, err
		}
		rows = append(rows, closed...)
	}
	s.index, s.loaded = nil, true
	for _, r := range rows {
		s.Remember(r)
	}
	return s.index, nil
}

func (s *Store) list(args ...string) ([]Record, error) {
	var rows []Record
	out, err := s.Run(args...)
	if err == nil {
		err = json.Unmarshal(out, &rows)
	}
	return rows, err
}

// ReadKey reads one physical identity and caches it for slug and ancestor lookup.
func (s *Store) ReadKey(id string) (*Record, error) {
	if err := validRecordID(id); err != nil {
		return nil, err
	}
	if r, ok := s.keyed[id]; ok {
		return r, nil
	}
	out, err := s.Run("show", id, "--json")
	if err != nil {
		return nil, err
	}
	var rows []Record
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, err
	}
	if len(rows) != 1 || rows[0].ID != id {
		return nil, fmt.Errorf("keyed read returned no unique record: %s", termsafe.Escape(id))
	}
	if s.keyed == nil {
		s.keyed = map[string]*Record{}
	}
	s.keyed[id] = &rows[0]
	return &rows[0], nil
}

func validRecordID(id string) error {
	if err := idvalidate.BeadID(id); err != nil {
		if _, parseErr := kernelid.Parse(id); parseErr != nil {
			return err
		}
	}
	return nil
}

// ResetIndex starts a new read pass after external store changes.
func (s *Store) ResetIndex() { s.loaded = false; s.index = nil; s.keyed = nil }

// Remember adds a record returned by a command-owned write to the index.
func (s *Store) Remember(r Record) { s.put(r) }

// RefreshWritten imports an external writer's result for a known write target.
// Call it under the phase lock before preparing the next write pass.
func (s *Store) RefreshWritten(key string) error {
	r, err := s.owned(key)
	if err != nil {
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
	if len(rows) != 1 || rows[0].ID != r.ID {
		return ErrCASMismatch
	}
	s.put(rows[0])
	return nil
}

func (s *Store) put(r Record) {
	// Own writes must have the same value types as a JSON read of the store.
	// The write paths have already checked that these records can be encoded.
	if data, err := json.Marshal(r); err == nil {
		var wire Record
		if json.Unmarshal(data, &wire) == nil {
			r = wire
		}
	}
	if s.keyed == nil {
		s.keyed = map[string]*Record{}
	}
	copy := r
	s.keyed[r.ID] = &copy
	for i, old := range s.index {
		if old.ID == r.ID {
			s.index[i] = r
			return
		}
	}
	s.index = append(s.index, r)
}

// Lookup resolves computed keys in either identity mode. Duplicate keys refuse.
func (s *Store) Lookup(key string) (*Record, error) {
	records, err := s.All()
	if err != nil {
		return nil, err
	}
	var found *Record
	for _, r := range records {
		if r.ID == key || r.Key() == key {
			if found != nil {
				return nil, collisionError(key)
			}
			copy := r
			found = &copy
		}
	}
	return found, nil
}

func collisionError(key string) error {
	return fmt.Errorf("id-collision: %s; remove that bead with bd", termsafe.Escape(key))
}

// Collision refuses an identity occupied by a record without the matching tuple.
func (s *Store) Collision(key string, t Tuple) error {
	r, err := s.Lookup(key)
	if err != nil || r == nil {
		return err
	}
	have, ok, err := r.Tuple()
	if err != nil || !ok || !reflect.DeepEqual(have, t) {
		return collisionError(key)
	}
	return nil
}

type CreateRecord struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Parent   string         `json:"parent"`
	Title    string         `json:"title"`
	Tuple    Tuple          `json:"tuple"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

var ErrCASMismatch = errors.New("store status changed concurrently")

type exitCoder interface{ ExitCode() int }

// SetStatusIf makes one compare-and-set write and preserves the mismatch sentinel.
func (s *Store) SetStatusIf(key, from, to string) error {
	return s.SetStatusMetadataIf(key, from, to, nil)
}

// SetStatusMetadataIf commits a status and its lease metadata in one guarded write.
func (s *Store) SetStatusMetadataIf(key, from, to string, updates map[string]any) error {
	if _, err := checkMetadataSize(key, updates, "update size"); err != nil {
		return err
	}
	r, err := s.owned(key)
	if err != nil {
		return err
	}
	args := []string{"update", r.ID, "--status", to, "--if-status", from}
	metadata := mergedMetadata(r.Metadata, updates)
	if updates != nil {
		// The lease writer grants through this path, so it keeps the claim it replaces.
		if e := retainRawClaim(r, updates, metadata); e != nil {
			return e
		}
		arg, cleanup, e := s.metadataArg(key, metadata)
		if e != nil {
			return e
		}
		defer cleanup()
		args = append(args, "--metadata", arg)
	}
	if s.stage != nil {
		s.stage.writes = append(s.stage.writes, stagedWrite{Kind: "status", Key: key, From: from, To: to, Metadata: updates, Receipt: updates[KeyClose] != nil})
		r.Status, r.Metadata = to, metadata
		s.put(*r)
		return nil
	}
	_, err = s.Run(args...)
	var code exitCoder
	if errors.As(err, &code) && code.ExitCode() == 13 {
		return ErrCASMismatch
	}
	if err == nil {
		r.Status, r.Metadata = to, metadata
		s.put(*r)
	}
	return err
}

// retainRawClaim records a raw claim when a lease replaces it. Flag rules stay read-only.
func retainRawClaim(r *Record, updates, metadata map[string]any) error {
	newLease, granting, leaseErr := Decode[LeaseRecord](updates, KeyLease)
	oldLease, leased, oldErr := Decode[LeaseRecord](r.Metadata, KeyLease)
	if granting && leaseErr == nil && newLease.Generation > 0 && newLease.TokenHash != "" && r.Status == "in_progress" && (oldErr != nil || !leased || oldLease.Generation < 1 || oldLease.TokenHash == "") {
		claims, _, err := Decode[[]RawClaim](r.Metadata, KeyRawClaims)
		if err != nil {
			return err
		}
		metadata[KeyRawClaims] = append(claims, RawClaim{At: Now().UTC()})
	}
	return nil
}

// WithCASRetry rereads and reruns once after a compare-and-set mismatch.
func WithCASRetry(fn func() error) error {
	err := fn()
	if !errors.Is(err, ErrCASMismatch) {
		return err
	}
	if err = fn(); errors.Is(err, ErrCASMismatch) {
		return fmt.Errorf("store changed twice; retry the command: %w", err)
	}
	return err
}

func (s *Store) owned(key string) (*Record, error) {
	r, err := s.Lookup(key)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fmt.Errorf("record is absent: %s", termsafe.Escape(key))
	}
	// Physical IDs must pass the tracker grammar or the exact kernel grammar.
	if err := idvalidate.BeadID(r.ID); err != nil {
		if _, parseErr := kernelid.Parse(r.ID); parseErr != nil {
			return nil, err
		}
	}
	if key == s.Epic {
		return r, nil
	}
	if t, err := kernelid.Parse(key); err == nil && t.Epic == s.Epic {
		if err = s.Collision(key, t); err != nil {
			return nil, err
		}
		return r, nil
	}
	epic, err := s.Lookup(s.Epic)
	if err != nil {
		return nil, err
	}
	if epic != nil {
		links, _, err := Decode[Links](epic.Metadata, KeyLinks)
		if err != nil {
			return nil, err
		}
		for _, link := range links {
			if link.ID == key {
				return r, nil
			}
		}
	}
	return nil, fmt.Errorf("foreign record: %s", termsafe.Escape(key))
}

// WriteMetadata merges named records without replacing unrelated metadata.
func (s *Store) WriteMetadata(key string, updates map[string]any) error {
	if _, err := checkMetadataSize(key, updates, "update size"); err != nil {
		return err
	}
	r, err := s.owned(key)
	if err != nil {
		return err
	}
	metadata := map[string]any{}
	for k, v := range r.Metadata {
		metadata[k] = v
	}
	if s.stage != nil && s.stage.identity != "" && key == s.stage.lastReceipt && updates[KeyClose] != nil {
		updates = mergedMetadata(updates, Metadata(KeyPending, nil))
	}
	for k, v := range updates {
		metadata[k] = v
	}
	if err := retainRawClaim(r, updates, metadata); err != nil {
		return err
	}
	if s.stage != nil {
		s.stage.metadata(key, updates)
		r.Metadata = metadata
		s.put(*r)
		return nil
	}
	arg, cleanup, err := s.metadataArg(key, metadata)
	if err != nil {
		return err
	}
	defer cleanup()
	_, err = s.Run("update", r.ID, "--metadata", arg)
	if err == nil {
		r.Metadata = metadata
		s.put(*r)
	}
	return err
}
func (s *Store) WriteReceipt(key string, receipt Receipt) error {
	return s.WriteMetadata(key, Metadata(KeyClose, receipt))
}

// AddLink writes only between the computed or recorded identities of this epic.
func (s *Store) AddLink(downstream, upstream string) error {
	down, err := s.owned(downstream)
	if err != nil {
		return err
	}
	up, err := s.owned(upstream)
	if err != nil {
		return err
	}
	if s.stage != nil {
		s.stage.writes = append(s.stage.writes, stagedWrite{Kind: "link", Key: downstream, Upstream: upstream})
		down.Dependencies = append(down.Dependencies, Dependency{ID: up.ID, Type: "blocks"})
		s.put(*down)
		return nil
	}
	_, err = s.Run("dep", "add", down.ID, up.ID, "--type", "blocks")
	if err == nil {
		down.Dependencies = append(down.Dependencies, Dependency{ID: up.ID, Type: "blocks"})
		s.put(*down)
	}
	return err
}

// RequireStepType refuses a store that has not declared the kernel step type.
func RequireStepType(root string) error {
	for _, value := range bead.CustomTypes(root) {
		if value == "step" {
			return nil
		}
	}
	return termsafe.NewFailure("custom issue type step is missing", "mindspec setup")
}

func markedTitle(title string) string {
	if strings.HasPrefix(title, "[mindspec]") {
		return title
	}
	return "[mindspec] " + title
}

// Create creates or reuses one computed identity and never adopts a collision.
func (s *Store) Create(c CreateRecord) (*Record, error) { return s.create(c) }

func (s *Store) create(c CreateRecord) (*Record, error) {
	t, err := kernelid.Parse(c.ID)
	if err != nil || t != c.Tuple || t.Epic != s.Epic {
		return nil, fmt.Errorf("create needs a matching kernel tuple")
	}
	canonical, err := kernelid.Format(t)
	if err != nil || c.ID != canonical {
		return nil, fmt.Errorf("create needs a canonical kernel identity")
	}
	if c.Type != "step" && c.Type != "decision" {
		return nil, fmt.Errorf("kernel type must be step or decision")
	}
	if (t.Kind == "decision") != (c.Type == "decision") {
		return nil, fmt.Errorf("type does not match kernel kind")
	}
	metadata := mergedMetadata(c.Metadata, map[string]any{KeyTuple: c.Tuple, KeyID: ComputedKey(c.ID)})
	if _, err := CheckMetadataSize(c.ID, metadata); err != nil {
		return nil, err
	}
	if err = s.Collision(c.ID, c.Tuple); err != nil {
		return nil, err
	}
	existing, err := s.Lookup(c.ID)
	if err != nil || existing != nil {
		return existing, err
	}
	parent, err := s.owned(c.Parent)
	if err != nil {
		return nil, err
	}
	if s.stage != nil {
		s.stage.writes = append(s.stage.writes, stagedWrite{Kind: "create", Create: &c})
		r := Record{ID: c.ID, Parent: parent.ID, Title: markedTitle(c.Title), Type: c.Type, Status: "open", Labels: []string{"mindspec", "spec:" + s.Spec, identityLabelPrefix + c.ID}, Metadata: metadata}
		s.put(r)
		return &r, nil
	}
	// A prepared snapshot cannot prove absence at commit time. The caller holds
	// the phase lock; read only the identity this create will write.
	if err := s.checkCreateAbsent(c.ID); err != nil {
		return nil, err
	}

	arg, cleanup, err := s.metadataArg(c.ID, metadata)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	args := []string{"create", markedTitle(c.Title), "--type", c.Type, "--parent", parent.ID, "--labels", "mindspec,spec:" + s.Spec + "," + identityLabelPrefix + c.ID, "--no-inherit-labels", "--metadata", arg, "--json"}
	if s.NativeIDs {
		args = append(args, "--id", c.ID)
	}
	out, err := s.Run(args...)
	if err != nil {
		return nil, err
	}
	var record Record
	if err = json.Unmarshal(out, &record); err != nil {
		return nil, err
	}
	if record.ID == "" {
		return nil, fmt.Errorf("create returned no identity")
	}
	s.put(record)
	return &record, nil
}

const identityLabelPrefix = "mindspec-key:"

func (s *Store) checkCreateAbsent(key string) error {
	out, err := s.Run("list", "--label", "spec:"+s.Spec, "--label", identityLabelPrefix+key, "--all", "--json", "-n", "0")
	if err != nil {
		return err
	}
	var rows []Record
	if err := json.Unmarshal(out, &rows); err != nil {
		return err
	}
	if len(rows) != 0 {
		return fmt.Errorf("create identity changed before the write: %w\nrecovery: rerun the same command", ErrCASMismatch)
	}
	return nil
}
