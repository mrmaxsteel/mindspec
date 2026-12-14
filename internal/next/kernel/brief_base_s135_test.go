package kernel

import (
	"os/exec"
	"strings"
	"testing"
)

func TestS135BriefBaseAllSources(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			git := func(args ...string) string {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = dir
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			git("init", "-q", "--object-format="+format)
			git("-c", "user.name=K", "-c", "user.email=k@example.invalid", "commit", "-q", "--allow-empty", "-m", "base")
			base := git("rev-parse", "HEAD")
			git("-c", "user.name=K", "-c", "user.email=k@example.invalid", "commit", "-q", "--allow-empty", "-m", "subject")
			subject := git("rev-parse", "HEAD")
			side := git("-c", "user.name=K", "-c", "user.email=k@example.invalid", "commit-tree", base+"^{tree}", "-p", base, "-m", "side")
			for _, source := range []string{"fork", "validation"} {
				for name, value := range map[string]string{"valid": strings.ToUpper(base), "equal": subject, "side": side, "short": base[:12], "absent": strings.Repeat("f", len(base)), "invalid": "main"} {
					t.Run(source+"/"+name, func(t *testing.T) {
						s := State{Root: dir, Epic: "e", Steps: []string{"i"}, Records: map[string]Record{
							"e": {Metadata: map[string]any{"mindspec_fork_sha": value}},
							"i": {Status: "closed", Metadata: map[string]any{KeyTuple: Tuple{Kind: "implement", WorkItem: "item"}, KeyClose: Receipt{Kind: "passed", Retally: "fixture"}, KeyLease: LeaseRecord{ClaimBase: value}}},
						}}
						got, err := briefBase(s, "", subject)
						if source == "validation" {
							got, err = strictBriefBase(dir, value, subject)
						}
						if name == "valid" {
							if err != nil || got != base {
								t.Fatalf("full ancestor: got %q, error %v", got, err)
							}
						} else if err == nil || got != "" {
							t.Fatalf("accepted %s base %q: %q, %v", source, value, got, err)
						}
						if source == "fork" && name != "valid" {
							_, recovery, ok := strings.Cut(err.Error(), "\nrecovery: ")
							_, selected, field := strings.Cut(recovery, "mindspec_fork_sha='")
							if !ok || !field {
								t.Fatal(err)
							}
							selected = strings.TrimSuffix(selected, "'")
							if selected == "<strict-ancestor-commit>" {
								selected = base
							}
							s.Records["e"].Metadata["mindspec_fork_sha"] = selected
							if got, err := briefBase(s, "", subject); err != nil || got != base {
								t.Fatalf("recovery did not repair the fork: %q, %v", got, err)
							}
						}
					})
				}
			}
		})
	}
}

func TestS135BriefClaimBaseEqualsSubject(t *testing.T) {
	t.Parallel()

	s := State{Steps: []string{"i"}, Records: map[string]Record{
		"i": {Status: "closed", Metadata: map[string]any{KeyTuple: Tuple{Kind: "implement", WorkItem: "item"}, KeyClose: Receipt{Kind: "passed", Retally: "fixture"}, KeyLease: LeaseRecord{ClaimBase: "same-subject"}}},
	}}
	got, err := briefBase(s, "item", "same-subject")
	if err != nil || got != "same-subject" {
		t.Fatalf("claim base changed: %q, %v", got, err)
	}
}
