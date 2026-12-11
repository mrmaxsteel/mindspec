package kernel

import (
	"encoding/json"
)

// submissionIdentity binds the continuation to evidence and the caller's lease.
func submissionIdentity(options SubmitOptions, record string) string {
	value := struct {
		Step, Lease, Record, Commit, Answer, Reason string
		RecordFile, ArtifactFile                    bool
		Repair                                      bool
	}{options.Step, tokenHash(options.Lease), recordDigest([]byte(record)), options.Commit, options.Answer, options.Reason, options.Record != "", options.Artifact != "", options.Repair}
	data, _ := json.Marshal(value)
	return recordDigest(data)
}

func resumeSubmission(s State, options SubmitOptions) (bool, Output, error) {
	if s.Store == nil || options.Repair {
		return false, Output{}, nil
	}
	r, err := s.Store.Lookup(options.Step)
	if err != nil {
		return false, Output{}, err
	}
	if r == nil {
		return false, Output{}, nil
	}
	pending, _, err := Decode[pendingSubmission](r.Metadata, KeyPending)
	if err != nil {
		return true, Output{}, err
	}
	if pending.Identity == "" {
		return false, Output{}, nil
	}
	lease, _, err := CurrentLease(s, *r)
	if err != nil {
		return true, Output{}, err
	}
	if pending.Generation != lease.Generation {
		// Rebuild against the current grant, including supersede bookkeeping.
		return false, Output{}, nil
	}
	if receipt, has, _ := Decode[Receipt](r.Metadata, KeyClose); has && receipt.Kind == "superseded" {
		return false, Output{}, nil
	}
	if err := validatePendingWrites(pending); err != nil {
		return true, Output{}, err
	}
	if pending.Primary != r.Key() {
		return true, Output{}, actorFailure("pending submission has another target")
	}
	record := ""
	if options.Record != "" {
		record, err = readRecordFile(s, r.Key(), options.Record)
	} else if options.Artifact != "" {
		t, _, e := r.Tuple()
		if e != nil {
			return true, Output{}, e
		}
		record, err = slotRecord(s, t, options.Artifact)
	} else if options.Repair {
		data, e := recordBytes(*r)
		if e != nil {
			return true, Output{}, e
		}
		record = string(data)
	}
	if err != nil {
		return true, Output{}, err
	}
	if submissionIdentity(options, record) != pending.Identity {
		message := "submission differs from the pending result; retry with the same evidence and lease"
		if t, _, _ := r.Tuple(); t.Kind == "verify" {
			message = "mindspec_closing differs from this submission"
		}
		return true, Output{}, actorFailure(message)
	}
	if options.Answer == "" && !options.Repair {
		lease, _, err := CurrentLease(s, *r)
		if err != nil {
			return true, Output{}, err
		}
		var result Receipt
		last := pending.Writes[len(pending.Writes)-1]
		result, _, err = Decode[Receipt](last.Metadata, KeyClose)
		if err != nil {
			return true, Output{}, err
		}
		pendingRecord := *r
		if pendingRecord.Status == "closed" && pendingRecord.Metadata[KeyClose] == nil {
			// The matching continuation proves this close belongs to this submit.
			pendingRecord.Status = "in_progress"
		}
		generation, err := submitGeneration(pendingRecord, lease, options.Lease, Receipt{}, false)
		if err != nil {
			return true, Output{}, err
		}
		if generation != result.Generation {
			return true, Output{}, actorFailure("pending submission belongs to another lease generation")
		}
	}
	// Resolve the metadata directory before the phase lock.
	if s.Store.metadataDir == "" {
		s.Store.metadataDir, err = KernelTempDir(s.Root)
		if err != nil {
			return true, Output{}, err
		}
	}
	if err = s.Store.commitPlan(pending, nil); err != nil {
		return true, Output{}, err
	}
	fresh, err := ReadState(s.Store, s.SpecID, s.SpecDir)
	if err != nil {
		return true, Output{}, err
	}
	if options.Answer != "" {
		out, err := Answer(fresh, options.Step, options.Answer)
		return true, out, err
	}
	result, err := Pass(Rules(), fresh, false)
	if err != nil {
		return true, Output{}, err
	}
	output := OutputForPass(result, fresh, true)
	return true, output, nil
}

func validatePendingWrites(p pendingSubmission) error {
	if p.Primary == "" || p.Identity == "" || len(p.Writes) == 0 {
		return actorFailure("pending submission is incomplete")
	}
	last := p.Writes[len(p.Writes)-1]
	if last.Key != p.Primary || !last.Receipt || last.Metadata[KeyClose] == nil {
		return actorFailure("pending submission has no final receipt")
	}
	return nil
}
