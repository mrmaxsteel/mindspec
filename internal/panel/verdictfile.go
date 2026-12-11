package panel

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"

	"github.com/mrmaxsteel/mindspec/internal/safefile"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

// ErrVerdictFileSize marks a file that cannot count as a stored verdict.
// A state scan can leave its slot open; repair must reject its bytes.
var ErrVerdictFileSize = errors.New("verdict file size is not valid")

// ReadVerdictFile reads a regular verdict file without following its final
// symlink or waiting on a pipe. A v2 file above the incoming limit must match
// the latest submission hash. All v2 files enforce MaxStoredVerdictBytes.
func ReadVerdictFile(path string, schema int) ([]byte, error) {
	f, err := safefile.Open(path)
	if err != nil {
		return nil, err
	}
	var reader io.Reader = f
	if schema == 2 {
		reader = io.LimitReader(f, MaxStoredVerdictBytes+1)
	}
	data, err := io.ReadAll(reader)
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if schema == 2 && len(data) > MaxStoredVerdictBytes {
		return nil, termsafe.NewWrappedFailure(ErrVerdictFileSize, fmt.Sprintf("stored verdict exceeds %d bytes", MaxStoredVerdictBytes), "resubmit through the slot tool call with a verdict of at most "+strconv.Itoa(MaxVerdictBytes)+" bytes")
	}
	if schema == 2 && len(data) > MaxVerdictBytes {
		match := verdictFileRE.FindStringSubmatch(filepath.Base(path))
		if match != nil {
			round, err := strconv.Atoi(match[2])
			if err == nil {
				latest, err := LatestSubmissions(filepath.Dir(path), round)
				if err != nil {
					return nil, err
				}
				if sub := latest[match[1]]; sub.Seq > 0 && sub.FileSHA256 == findingHash(data) {
					return data, nil
				}
			}
		}
		return nil, termsafe.NewWrappedFailure(ErrVerdictFileSize, fmt.Sprintf("verdict file is larger than %d bytes and has no matching latest submission", MaxVerdictBytes), "resubmit through the slot tool call with a verdict of at most "+strconv.Itoa(MaxVerdictBytes)+" bytes")
	}
	return data, nil
}
