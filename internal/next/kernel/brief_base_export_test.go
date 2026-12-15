package kernel

// BriefBaseForTest exposes the whole-spec brief base to external tests.
func BriefBaseForTest(s State, subject string) (string, error) {
	return briefBase(s, "", subject)
}
