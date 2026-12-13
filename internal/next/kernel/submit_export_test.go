package kernel

// VerifyCloseWritesForTest exposes the production projection to timestamp checks.
func VerifyCloseWritesForTest(s State, r Record, receipt Receipt) ([]Write, error) {
	return verifyCloseWrites(s, r, receipt)
}
