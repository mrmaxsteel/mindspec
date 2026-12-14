package kernel

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

// LeaseDeps supplies the workflow worktree adapter without importing it.
type LeaseDeps struct {
	EnsureWorktree func(root, workItem, specID string) (string, error)
}
type LeaseOptions struct {
	ToolBinding string
	Step        string
	Renew       string
	Release     string
	Take        bool
	Reason      string
}
type LeaseResult struct {
	SubmissionToken string
	Token           string
	Lease           LeaseRecord
	Worktree        string
	Warnings        []string
}

func Lease(state State, options LeaseOptions, deps LeaseDeps) (LeaseResult, error) {
	var result LeaseResult
	if !state.Enrolled {
		return result, ErrPreKernel
	}
	if state.Store == nil {
		return result, actorFailure("operation needs a store")
	}
	advancePhase := false
	cachePhase := false
	staged, err := state.Store.Stage()
	if err != nil {
		return result, err
	}
	state.Store = staged
	err = func() error {
		epic, err := staged.Lookup(state.Epic)
		if err != nil {
			return err
		}
		if epic == nil {
			return actorFailure("epic is missing")
		}
		s := state
		err = WithCASRetry(func() error {
			s, err := refreshActorState(s)
			if err != nil {
				return err
			}
			if err = syncLeaseClock(&s); err != nil {
				return err
			}
			r, t, err := actorRecord(s, options.Step, false)
			if err != nil {
				return err
			}
			if options.ToolBinding != "" {
				if t.Kind == "review-slot" || options.Renew != "" || options.Release != "" {
					return actorFailure("tool binding requires a new lease of an agent step other than a review slot", "mindspec lease "+briefQuote(r.Key()))
				}
				cfg, err := config.Load(s.configRoot())
				if err != nil {
					return err
				}
				runner, ok := cfg.RunnerFor(options.ToolBinding)
				if !ok || runner.ToolAttach == "" {
					return termsafe.NewFailure("runner has no tool attachment", "add tool_attach: codex to the runner, or run mindspec lease "+briefQuote(r.Key())+" without --tool-binding")
				}
			}
			if err = refuseHalt(s); err != nil {
				return err
			}
			if r.Status == "closed" {
				return actorFailure("step is closed: "+r.Key(), actorSelectionRecovery)
			}
			if err = actorBlockers(s, r); err != nil {
				return err
			}
			modes := 0
			for _, enabled := range []bool{options.Renew != "", options.Release != "", options.Take} {
				if enabled {
					modes++
				}
			}
			if modes > 1 || (options.Take && strings.TrimSpace(options.Reason) == "") || (!options.Take && options.Reason != "") {
				return actorFailure("use one lease operation; lease --take requires --reason", "mindspec lease "+briefQuote(r.Key())+" --take --reason <text>")
			}
			ttl, err := time.ParseDuration(s.Policy.LeaseTTL)
			if err != nil || ttl <= 0 {
				return actorFailure("pinned lease duration is invalid", "restore the pinned lease duration from a valid backup, then run mindspec lease "+briefQuote(r.Key()))
			}
			lease, _, err := CurrentLease(s, r)
			if err != nil {
				return err
			}
			updates := map[string]any{}
			status := "in_progress"
			if options.Renew != "" || options.Release != "" {
				token := options.Renew
				if options.Release != "" {
					token = options.Release
				}
				if !matchesToken(lease, token) {
					return actorFailure("lease token is not current", "mindspec lease "+briefQuote(r.Key())+" --take --reason <text>")
				}
				if options.Release != "" {
					lease.TokenHash = ""
					lease.SubmissionSHA256 = ""
					lease.ToolBinding = ""
					lease.Expires = s.At
					status = "open"
				} else {
					lease.Expires = s.At.Add(ttl)
				}
			} else {
				if lease.TokenHash != "" && lease.Expires.After(s.At) && !options.Take {
					return fmt.Errorf("step has a live lease: %s\nrecovery: mindspec lease --take %s --reason <text>", termsafe.Escape(r.Key()), termsafe.Escape(r.Key()))
				}
				revokedHash := lease.TokenHash
				var subject Subject
				if options.Take {
					if t.Kind != "implement" {
						subject, _, err = Decode[Subject](r.Metadata, KeySubject)
						if err != nil {
							return pathFailure(err, "cannot read step subject: ", "mindspec next-action")
						}
					}
				}
				var secret [32]byte
				if _, err = rand.Read(secret[:]); err != nil {
					return err
				}
				result.Token = fmt.Sprintf("%d.%s", lease.Generation+1, hex.EncodeToString(secret[:]))
				lease.Generation++
				lease.Ended = ""
				lease.SubmissionSHA256, lease.ToolBinding = "", ""
				if t.Kind != "review-slot" {
					result.SubmissionToken, lease.SubmissionSHA256, err = panel.MintToken()
					if err != nil {
						return err
					}
					lease.ToolBinding = options.ToolBinding
				}
				lease.TokenHash = tokenHash(result.Token)
				lease.Expires = s.At.Add(ttl)
				if t.Kind == "implement" {
					if deps.EnsureWorktree == nil {
						return actorFailure("implementation lease needs a worktree adapter", "mindspec lease "+briefQuote(r.Key()))
					}
					result.Worktree, err = deps.EnsureWorktree(s.Root, t.WorkItem, s.SpecID)
					if err != nil {
						return err
					}
					if lease.ClaimBase == "" {
						branch, err := workspace.BeadBranch(t.WorkItem)
						if err != nil {
							return err
						}
						lease.ClaimBase, err = actorGit(s.Root, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
						if err != nil {
							return err
						}
					}
				}
				if options.Take {
					if t.Kind == "implement" {
						subject.Commit = lease.ClaimBase
					}
					history, has, err := Decode[[]TakeReason](r.Metadata, KeyTakes)
					if err != nil {
						return err
					}
					if !has {
						old, ok, err := Decode[TakeReason](r.Metadata, KeyTake)
						if err != nil {
							return err
						}
						if ok && old.Generation > 0 {
							history = append(history, old)
						}
					}
					take := TakeReason{Via: "lease", Reason: options.Reason, At: s.At, Generation: lease.Generation, RevokedTokenHash: revokedHash, Subject: subject.Commit}
					updates[KeyTakes] = append(history, take)
					updates[KeyTake] = take
				}
			}
			updates[KeyLease] = lease
			if err = s.Store.SetStatusMetadataIf(r.Key(), r.Status, status, updates); err != nil {
				return err
			}
			result.Lease = lease
			advancePhase = t.Kind == "implement" && options.Release == ""
			return nil
		})
		if err != nil {
			return err
		}
		cachePhase = advancePhase
		return nil
	}()
	if err == nil {
		err = staged.Commit()
	}
	if err != nil {
		return LeaseResult{}, err
	}
	if cachePhase {
		// The claim is durable. A cache failure must preserve its token.
		source := staged.stage.source
		cacheErr := phase.WithPhaseWriteLock(state.Root, state.Epic, source.WriteMetadata, func(stored string, present bool) (map[string]any, error) {
			if stored == "plan" || (stored == "" && !present) {
				return map[string]any{"mindspec_phase": "implement", "mindspec_phase_semantics": "v2"}, nil
			}
			return nil, nil
		}, func() (string, bool, error) {
			if err := source.CheckUnchanged(state.Epic); err != nil {
				return "", false, err
			}
			epic, err := source.Lookup(state.Epic)
			if err != nil || epic == nil {
				return "", false, actorFailure("epic is missing")
			}
			raw, present := epic.Metadata["mindspec_phase"]
			stored, _ := raw.(string)
			return stored, present, nil
		})
		if cacheErr != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("phase cache update failed: %s\nrecovery: mindspec repair phase %s", termsafe.Escape(cacheErr.Error()), idrender.Spec(state.SpecID)))
		}
	}
	return result, nil
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "sha256:" + hex.EncodeToString(sum[:])
}
func matchesToken(lease LeaseRecord, token string) bool {
	return token != "" && lease.Generation > 0 && lease.TokenHash != "" && panel.TokenMatches(token, strings.TrimPrefix(lease.TokenHash, "sha256:"))
}

const actorSelectionRecovery = "mindspec next-action --apply; select an open actor step from the actions and rerun the command"

func actorFailure(message string, recovery ...string) error {
	command := "mindspec next-action"
	if len(recovery) != 0 {
		command = recovery[0]
	}
	return termsafe.NewFailure(message, command)
}
func refuseHalt(s State) error {
	ids := []string{}
	for id, answer := range s.Answers() {
		if answer.Option == "halt" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) > 0 {
		return termsafe.NewFailure(fmt.Sprintf("spec is halted by %s (%s)", ids[0], idrender.Spec(s.SpecID)), "mindspec next-action "+idrender.Spec(s.SpecID))
	}
	return nil
}
func withActorLock(s State, fn func(State) error) error {
	if s.Store == nil {
		return actorFailure("operation needs a store")
	}
	staged, err := s.Store.Stage()
	if err != nil {
		return err
	}
	s.Store = staged
	fresh, err := refreshActorState(s)
	if err != nil {
		return err
	}
	if err = syncLeaseClock(&fresh); err != nil {
		return err
	}
	if err = fn(fresh); err != nil {
		return err
	}
	return staged.Commit()
}

// WithWritePlan validates work before a short, keyed compare-and-write lock.
func WithWritePlan(s State, fn func(State) error) error { return withActorLock(s, fn) }
func refreshActorState(s State) (State, error)          { return ReadState(s.Store, s.SpecID, s.SpecDir) }
func actorRecord(s State, id string, decision bool) (Record, Tuple, error) {
	r, ok := s.Records[id]
	if !ok {
		for _, candidate := range s.Records {
			if candidate.ID == id {
				r, ok = candidate, true
				break
			}
		}
	}
	t, err := kernelid.Parse(r.Key())
	have, present, e := r.Tuple()
	if !ok || err != nil || e != nil || !present || t != have || t.Epic != s.Epic {
		return Record{}, Tuple{}, actorFailure("foreign step: "+id, actorSelectionRecovery)
	}
	if t.WorkItem != "" {
		recorded := false
		for _, item := range s.Items {
			recorded = recorded || item == t.WorkItem
		}
		if !recorded {
			return Record{}, Tuple{}, actorFailure("work item is not in the approved plan: "+t.WorkItem, actorSelectionRecovery)
		}
	}
	valid := t.Kind == "implement" || t.Kind == "review-slot" || t.Kind == "fix" || recordKind(t.Kind)
	if decision {
		valid = t.Kind == "decision"
	}
	if !valid {
		return Record{}, Tuple{}, actorFailure("identity is not an actor step: "+id, actorSelectionRecovery)
	}
	return r, t, nil
}

// actorBlockers reads foreign upstreams too, without making them write targets.
func actorBlockers(s State, target Record) error {
	all, err := s.Store.All()
	if err != nil {
		return err
	}
	records := map[string]Record{}
	for _, r := range all {
		records[r.ID] = r
		records[r.Key()] = r
	}
	seen := map[string]bool{}
	var visit func(Record, bool) error
	visit = func(r Record, upstream bool) error {
		held := r.Status == "blocked" || r.Status == "deferred" || r.Status == "on_hold"
		lease, _, e := CurrentLease(s, r)
		if e != nil {
			return e
		}
		if r.ID != target.ID && lease.TokenHash != "" && lease.Expires.After(s.At) {
			held = true
		}
		if held || (upstream && r.Status != "closed") {
			return actorFailure("step is held or blocked by "+r.Key(), "clear the hold or finish the named blocker, then run mindspec next-action")
		}
		if seen[r.ID] {
			return nil
		}
		seen[r.ID] = true
		parent := r.Parent
		for _, d := range r.Dependencies {
			id := d.ID
			if d.DependsOnID != "" {
				id = d.DependsOnID
			}
			if d.Type == "parent-child" {
				parent = id
			}
			if d.Type == "blocks" {
				up, ok := records[id]
				if !ok {
					found, err := s.Store.ReadKey(id)
					if err != nil || found == nil {
						return actorFailure("cannot read blocker "+id, "correct the missing blocker link or restore the blocker from a valid backup, then run mindspec next-action")
					}
					up = *found
					records[id] = up
				}
				if e = visit(up, true); e != nil {
					return e
				}
			}
		}
		if parent != "" {
			p, ok := records[parent]
			if !ok {
				found, err := s.Store.ReadKey(parent)
				if err != nil || found == nil {
					return actorFailure("cannot read ancestor "+parent, "correct the missing parent link or restore the parent from a valid backup, then run mindspec next-action")
				}
				p = *found
				records[parent] = p
			}
			if e = visit(p, false); e != nil {
				return e
			}
		}
		return nil
	}
	if err = visit(target, false); err != nil {
		return err
	}
	tuple, _, _ := target.Tuple()
	for _, decision := range s.OpenDecisions() {
		dt, _, _ := decision.Tuple()
		if dt.Gate == tuple.Gate && (dt.Cause != "limit" || tuple.Kind == "fix") {
			return actorFailure("answer the decision first: "+decision.Key(), "mindspec submit "+briefQuote(decision.Key())+" --answer <option>")
		}
	}
	return nil
}

type openActorChild struct{ *termsafe.Failure }

func (e *openActorChild) Unwrap() error { return e.Failure }

func actorChildren(s State, target Record) error {
	all, err := s.Store.All()
	if err != nil {
		return err
	}
	for _, child := range all {
		if child.Status == "closed" {
			continue
		}
		parent := child.Parent
		for _, d := range child.Dependencies {
			if d.Type == "parent-child" {
				parent = d.ID
				if d.DependsOnID != "" {
					parent = d.DependsOnID
				}
			}
		}
		if parent == target.ID || parent == target.Key() {
			return &openActorChild{termsafe.NewFailure("open child prevents close: "+child.Key(), "finish or close the named child, then run mindspec next-action")}
		}
	}
	return nil
}
