package kernel

import (
	"encoding/json"
	"fmt"
	"os"
	"unicode/utf8"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

// SubmissionRecovery names the route that can supply this actor's token.
func SubmissionRecovery(s State, step string) string {
	r := s.Records[step]
	t, _, _ := r.Tuple()
	if t.Kind == "review-slot" {
		for _, reg := range s.Panels {
			if reg.Panel.KernelGate == "" {
				continue
			}
			if registration, has, _ := Decode[RegistrationRecord](s.Records[activeGate(s, t.Gate)].Metadata, KeyRegistration); has && registration.Slug == reg.Slug() {
				kind, _ := slotRunnerKind(s, reg.Slug(), fmt.Sprintf("R%d", t.Slot))
				return panel.SlotTokenRecovery(reg.Slug(), fmt.Sprintf("R%d", t.Slot), kind)
			}
		}
		return panel.SlotTokenRecovery("<slug>", fmt.Sprintf("R%d", t.Slot), "harness")
	}
	if r.Status == "closed" {
		return "use the original submission token; no command can issue a token for a closed step"
	}
	return "use --token - with the submission token from " + submissionLeaseCommand(s, r)
}

func submissionLeaseCommand(s State, r Record) string {
	command := "mindspec lease " + briefQuote(r.Key())
	lease, _, err := CurrentLease(s, r)
	if err == nil && lease.TokenHash != "" && lease.Expires.After(Now()) {
		command += " --take --reason 'Replace the submission token'"
	}
	return command
}

func noCurrentLease(step string) error {
	return termsafe.NewFailure("step has no current lease", "mindspec lease "+briefQuote(step))
}

// prepareSubmission resolves files, validates payloads and builds the locked
// authority check. Only the digest of the token can enter a write plan.
func prepareSubmission(s State, o SubmitOptions) (SubmitOptions, func(), error) {
	noop := func() {}
	r, t, err := actorRecord(s, o.Step, false)
	if err != nil {
		return o, noop, err
	}
	o.Step = r.Key()
	recovery := SubmissionRecovery(s, r.Key())
	if o.Lease != "" {
		return o, noop, termsafe.NewFailure("lease tokens do not authorize agent submissions", recovery)
	}
	if !o.Repair {
		if (t.Kind == "implement" || t.Kind == "fix") && o.Record != "" || t.Kind == "review-slot" && o.Record != "" ||
			recordKind(t.Kind) && (o.Artifact != "" || o.Commit != "") {
			return o, noop, actorFailure("artifact does not fit the step kind", "correct the evidence flags for this step, then run the submit command again")
		}
	}
	lease, _, err := CurrentLease(s, r)
	if err != nil {
		return o, noop, err
	}
	if o.Repair {
		if err := repairable(r, lease, validClose(s, r)); err != nil {
			return o, noop, err
		}
	} else if lease.Generation <= 0 || lease.TokenHash == "" {
		return o, noop, noCurrentLease(r.Key())
	}
	// Read a record once. The same bytes feed validation and continuation identity.
	if o.Payload == nil && o.Record != "" {
		raw, err := readRecordFile(s, r.Key(), o.Record)
		if err != nil {
			return o, noop, err
		}
		o.Payload = []byte(raw)
	}
	if o.Payload != nil && panel.PayloadContainsToken(o.Payload, o.Token) {
		return o, noop, termsafe.NewFailure("payload must not contain the submission credential", "remove the credential from the payload")
	}
	if o.Target != nil {
		target := *o.Target
		if target.Step != "" && target.Step != r.Key() {
			return o, noop, actorFailure("payload target differs from the step", "set the payload target to the leased step, then run the submit command again")
		}
		if target.Generation != 0 && target.Generation != lease.Generation {
			return o, noop, termsafe.NewFailure("submission target is no longer current", recovery)
		}
	}
	if o.Payload != nil && t.Kind != "review-slot" {
		if !utf8.Valid(o.Payload) {
			return o, noop, actorFailure("record must be valid UTF-8", "write the record as valid UTF-8, then run the submit command again")
		}
		if _, err := strictRecord[json.RawMessage](o.Payload); err != nil {
			return o, noop, err
		}
		if err := submissionHygiene(s, t.Kind, o.Payload); err != nil {
			return o, noop, err
		}
	}
	if t.Kind == "implement" || t.Kind == "fix" {
		if o.Payload != nil {
			value, err := strictRecord[struct {
				Step   string `json:"step"`
				Commit string `json:"commit"`
			}](o.Payload)
			if err != nil {
				return o, noop, err
			}
			if value.Step != r.Key() {
				return o, noop, actorFailure("payload step differs from the target", "set the payload step to the leased step, then run the submit command again")
			}
			o.Commit = value.Commit
			o.Payload = nil
		}
		raw, _ := json.Marshal(map[string]string{"step": r.Key(), "commit": o.Commit})
		if err := panel.HygienePredicate(raw); err != nil {
			return o, noop, err
		}
	} else if t.Kind != "review-slot" {
		if o.Payload != nil {
			o.Record = "<payload>"
		}
	}
	var publication *panel.PreparedSubmission
	if t.Kind == "review-slot" {
		var raw []byte
		if o.Payload != nil {
			raw = o.Payload
		} else if o.Artifact != "" {
			read := slotRecord
			if o.Repair {
				read = slotRepairRecord
			}
			record, err := read(s, t, o.Artifact)
			if err != nil {
				return o, noop, err
			}
			raw = []byte(record)
		} else if o.Repair {
			if hasRecord(r) {
				raw, err = recordBytes(r)
			} else {
				path, e := slotVerdictPath(s, t)
				if e != nil {
					return o, noop, e
				}
				record, e := slotRepairRecord(s, t, path)
				raw, err = []byte(record), e
			}
			if err != nil {
				return o, noop, err
			}

		} else {
			return o, noop, actorFailure("submit needs one record, artifact or commit", "add the verdict with --artifact, then run the submit command again")
		}
		publication, err = prepareSlotPublication(s, r, o, raw)
		if err != nil {
			return o, noop, err
		}
		o.Payload = publication.Data
		if o.Artifact == "" && !o.Repair {
			o.Artifact = "<payload>"
		}
	}
	same := false
	receipt, has, err := Decode[Receipt](r.Metadata, KeyClose)
	if err != nil {
		return o, noop, err
	}
	if has && receipt.Generation == lease.Generation && ValidReceipt(s.Root, receipt, r.Metadata) == nil {
		if o.Payload != nil {
			same = receipt.RecordSHA256 == recordDigest(o.Payload)
		} else {
			same = receipt.Commit == o.Commit && o.Commit != ""
		}
	}
	pending, _, err := Decode[pendingSubmission](r.Metadata, KeyPending)
	if err != nil {
		return o, noop, err
	}
	record := ""
	if o.Payload != nil {
		record = string(o.Payload)
	}
	if pending.Generation == lease.Generation && pending.Primary == r.Key() && pending.Identity != "" && pending.Identity == submissionIdentity(o, record) {
		same = true
	}
	if publication != nil && publication.Existing {
		same = true
	}
	o.existingResult = same
	check := func() error {
		current := s
		current.At = Now()
		lease, _, err := CurrentLease(current, r)
		if err != nil {
			return err
		}
		if o.Repair {
			return repairable(r, lease, validClose(current, r))
		}
		if t.Kind != "review-slot" {
			phase.ObserveOperation("token-check")
		}
		if lease.Generation <= 0 || lease.TokenHash == "" || lease.Ended != "" || (!same && !lease.Expires.After(current.At)) {
			return noCurrentLease(r.Key())
		}
		if t.Kind != "review-slot" && !panel.TokenMatches(o.Token, lease.SubmissionSHA256) {
			return termsafe.NewFailure("submission token is invalid or missing", recovery)
		}
		return nil
	}
	oldCheck, oldStore, oldKeys, oldView := s.Store.submitCheck, s.Store.submitStore, s.Store.submitKeys, s.Store.submitView
	s.Store.submitCheck = check
	s.Store.submitKeys = []string{r.Key()}
	s.Store.submitView = publication

	if publication != nil {
		s.Store.submitStore = func() error { _, err := publication.Store(); return err }
	} else {
		s.Store.submitStore = nil
	}
	return o, func() {
		s.Store.submitCheck, s.Store.submitStore, s.Store.submitKeys, s.Store.submitView = oldCheck, oldStore, oldKeys, oldView
	}, nil
}

// submissionHygiene checks the form used by the disposition store.
// Keep the submitted bytes unchanged for receipt identity.
func submissionHygiene(s State, kind string, data []byte) error {
	if kind == "verify" {
		v, err := strictRecord[VerifyRecord](data)
		if err != nil {
			return err
		}
		for i := range v.Returns {
			ret := &v.Returns[i]
			if ret.Return == "refuted" {
				ret.Evidence, err = relativeVerifyEvidence(s.Root, ret.Evidence)
				if err != nil {
					return err
				}
			}
		}
		data, err = json.Marshal(v)
		if err != nil {
			return err
		}
	}
	return panel.HygienePredicate(data)
}

func prepareSlotPublication(s State, r Record, o SubmitOptions, data []byte) (*panel.PreparedSubmission, error) {
	t, _, _ := r.Tuple()
	registration, _, err := Decode[RegistrationRecord](s.Records[activeGate(s, t.Gate)].Metadata, KeyRegistration)
	if err != nil {
		return nil, err
	}
	var selected *panel.Registration
	for i := range s.Panels {
		if s.Panels[i].Slug() == registration.Slug {
			selected = &s.Panels[i]
			break
		}
	}
	if selected == nil {
		return nil, actorFailure("slot has no registered panel", "restore the gate registration from a valid backup, then run mindspec next-action")
	}
	reg := *selected
	lease, _, err := CurrentLease(s, r)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(s.configRoot())
	if err != nil {
		return nil, err
	}
	target := panel.SubmitTarget{Dir: reg.Dir, Spec: s.SpecID, Panel: reg.Slug(), Slot: fmt.Sprintf("R%d", t.Slot), Round: t.Round, Token: o.Token, Step: r.Key(), Generation: lease.Generation, Repair: o.Repair}
	if o.Target != nil {
		a := o.Target
		if a.Kind != "slot" || !samePanelDirectory(a.Dir, reg.Dir) || a.Panel != target.Panel || a.Slot != target.Slot || a.Round != target.Round || (a.Spec != "" && a.Spec != target.Spec) {
			return nil, actorFailure("payload target differs from the slot", "set the payload target to the registered slot, then run the submit command again")
		}
		target.Attempt, target.Via = a.Attempt, "launch"
	}
	if o.Artifact != "" {
		iso, err := config.IsolationRootFor(s.configRoot())
		if err != nil {
			return nil, err
		}
		layout, err := panel.NewSlotLayout(s.Root, iso, s.SpecID, reg.Slug(), t.Round, target.Slot)
		if err != nil {
			return nil, err
		}
		target.File, target.SlotDir = o.Artifact, layout.Dir
	}
	resolver := func(p panel.Panel, slot panel.RosterSlot) (panel.SubmitResolution, error) {
		family, model := slot.Family, slot.Model
		if family == "" {
			family = "harness"
		}
		lines, err := panel.ReadLedger(reg.Dir)
		if err != nil {
			return panel.SubmitResolution{}, err
		}
		for _, line := range lines {
			var sub panel.SubstitutionRecord
			if json.Unmarshal(line, &sub) == nil && sub.Record == panel.RecordSubstitution && sub.Round == p.Round && sub.Slot == slot.Slot {
				family, model = sub.ToFamily, sub.Model
			}
		}
		runner, ok := cfg.RunnerFor(family)
		if !ok {
			return panel.SubmitResolution{}, actorFailure("slot family has no runner", "configure a runner for the slot family, then run mindspec next-action")
		}
		gate := s.Records[activeGate(s, t.Gate)]
		return panel.SubmitResolution{Family: family, Model: model, RunnerKind: runner.Kind, RunnerSource: cfg.RunnerSource(family), Landed: gate.Status == "closed", ResolveSHA: func(short string) (string, error) {
			return actorGit(s.Root, "rev-parse", "--verify", short+"^{commit}")
		}}, nil
	}
	if o.Payload == nil {
		return panel.PrepareStoredSubmit(target, data, resolver)
	}
	return panel.PrepareSubmit(target, data, resolver)
}

// SlotLease returns the current lease needed to bind a slot launch.
func SlotLease(s State, step string) (LeaseRecord, error) {
	s.At = Now()
	r, t, err := actorRecord(s, step, false)
	if err != nil {
		return LeaseRecord{}, err
	}
	if t.Kind != "review-slot" {
		return LeaseRecord{}, actorFailure("step is not a review slot", "mindspec next-action; select a review slot and rerun the command")
	}
	lease, _, err := CurrentLease(s, r)
	if err != nil {
		return lease, err
	}
	if r.Status == "closed" || lease.Generation <= 0 || lease.TokenHash == "" || lease.Ended != "" || !lease.Expires.After(s.At) {
		return lease, noCurrentLease(r.Key())
	}
	return lease, nil
}

// StepToolSubmit sends an in-memory record through the same path as submit.
func StepToolSubmit(s State, t panel.ToolTarget, token string, payload []byte) (Output, error) {
	r, tuple, err := actorRecord(s, t.Step, false)
	if err != nil {
		return Output{}, actorFailure("tool target is not an agent step", "mindspec next-action; set the tool target to an agent step in this spec and call the submit tool again")
	}
	t.Step = r.Key()
	if t.Kind != "step" || tuple.Kind == "decision" || tuple.Kind == "review-slot" || (t.Spec != "" && t.Spec != s.SpecID) {
		return Output{}, actorFailure("tool target is not an agent step", "mindspec next-action; set the tool target to an agent step in this spec and call the submit tool again")
	}
	return Submit(s, SubmitOptions{Step: t.Step, Token: token, Payload: payload, Target: &t})
}

func slotRunnerKind(s State, slug, slotID string) (string, error) {
	cfg, err := config.Load(s.configRoot())
	if err != nil {
		return "", err
	}
	for _, reg := range s.Panels {
		if reg.Slug() != slug {
			continue
		}
		family := "harness"
		for _, slot := range reg.Panel.Roster {
			if slot.Slot == slotID && slot.Family != "" {
				family = slot.Family
			}
		}
		lines, err := panel.ReadLedger(reg.Dir)
		if err != nil {
			return "", err
		}
		for _, line := range lines {
			var sub panel.SubstitutionRecord
			if json.Unmarshal(line, &sub) == nil && sub.Record == panel.RecordSubstitution && sub.Round == reg.Panel.Round && sub.Slot == slotID {
				family = sub.ToFamily
			}
		}
		if runner, ok := cfg.RunnerFor(family); ok {
			return runner.Kind, nil
		}
	}
	return "harness", nil
}

func samePanelDirectory(a, b string) bool {
	first, e1 := os.Stat(a)
	second, e2 := os.Stat(b)
	return e1 == nil && e2 == nil && os.SameFile(first, second)
}

// stageSlotRegistration includes the gate in the locked compare for a new result.
func stageSlotRegistration(s State, step string) error {
	r, t, err := actorRecord(s, step, false)
	if err != nil || t.Kind != "review-slot" {
		return err
	}
	receipt, has, err := Decode[Receipt](r.Metadata, KeyClose)
	if err != nil {
		return err
	}
	if has && ValidReceipt(s.Root, receipt, r.Metadata) == nil {
		return nil
	}
	gate := activeGate(s, t.Gate)
	registration, _, err := Decode[RegistrationRecord](s.Records[gate].Metadata, KeyRegistration)
	if err != nil {
		return err
	}
	// Writing the registration makes the phase compare check gate status and round.
	return s.Store.WriteMetadata(gate, Metadata(KeyRegistration, registration))
}
