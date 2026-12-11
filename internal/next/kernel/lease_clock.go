package kernel

import "time"

// CurrentLease keeps the remaining TTL fixed while a lease is paused.
func CurrentLease(s State, r Record) (LeaseRecord, bool, error) {
	lease, has, err := Decode[LeaseRecord](r.Metadata, KeyLease)
	if err == nil && has && lease.PausedAt != nil && s.At.After(*lease.PausedAt) {
		lease.Expires = lease.Expires.Add(s.At.Sub(*lease.PausedAt))
		at := s.At
		lease.PausedAt = &at
	}
	return lease, has, err
}

func pauseLeases(s *State, at time.Time) error {
	for id, r := range s.Records {
		lease, has, err := Decode[LeaseRecord](r.Metadata, KeyLease)
		if err != nil {
			return err
		}
		if !has || lease.TokenHash == "" || lease.PausedAt != nil {
			continue
		}
		lease.PausedAt = &at
		if err := s.Store.WriteMetadata(id, Metadata(KeyLease, lease)); err != nil {
			return err
		}
		r.Metadata = mergedMetadata(r.Metadata, Metadata(KeyLease, lease))
		s.Records[id] = r
	}
	return nil
}

func syncLeaseClock(s *State) error {
	if s.Halted() {
		at := s.At
		for _, answer := range s.Answers() {
			if answer.Option == "halt" && !answer.At.IsZero() && answer.At.Before(at) {
				at = answer.At
			}
		}
		return pauseLeases(s, at)
	}
	for id, r := range s.Records {
		lease, has, err := CurrentLease(*s, r)
		if err != nil {
			return err
		}
		if !has || lease.PausedAt == nil {
			continue
		}
		lease.PausedAt = nil
		if err := s.Store.WriteMetadata(id, Metadata(KeyLease, lease)); err != nil {
			return err
		}
		r.Metadata = mergedMetadata(r.Metadata, Metadata(KeyLease, lease))
		s.Records[id] = r
	}
	return nil
}
