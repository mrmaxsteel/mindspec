package kernel

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

// ResolveScope resolves the slug before the first label-scoped list.
func ResolveScope(store *Store, cwd, spec, target string) (string, error) {
	selected := ""
	if spec != "" {
		refs, err := actorGit(store.Root, "for-each-ref", "--format=%(refname)", "refs/heads/spec/")
		if err != nil {
			return "", err
		}
		matches := []string{}
		for _, ref := range strings.Fields(refs) {
			id := strings.TrimPrefix(ref, "refs/heads/spec/")
			if id == spec {
				matches = []string{id}
				break
			}
			if strings.HasPrefix(id, spec+"-") || strings.HasSuffix(id, "-"+spec) {
				matches = append(matches, id)
			}
		}
		// A finalized spec has no branch. Its exact slug can still name
		// the spec document published in this checkout's current commit.
		if len(matches) == 0 && idvalidate.SpecID(spec) == nil {
			if dir, err := workspace.SpecDir(store.Root, spec); err == nil {
				if rel, err := filepath.Rel(store.Root, filepath.Join(dir, "spec.md")); err == nil {
					if _, err := actorGit(store.Root, "cat-file", "-e", "HEAD:"+filepath.ToSlash(rel)); err == nil {
						matches = []string{spec}
					}
				}
			}
		}
		if len(matches) != 1 {
			return "", termsafe.NewFailure("select one local spec branch", "rerun with --spec <id> naming a local spec branch")
		}
		selected = matches[0]
	}
	if target != "" {
		id := target
		if t, err := kernelid.Parse(target); err == nil {
			id = t.Epic
		}
		seen := map[string]bool{}
		for id != "" && !seen[id] {
			seen[id] = true
			r, err := store.ReadKey(id)
			if err != nil {
				return "", termsafe.NewWrappedFailure(err, "cannot read target "+termsafe.Escape(id), "rerun with --spec <id> and an existing target")
			}
			if r.Type == "epic" {
				store.Epic = r.ID
				slug, err := phase.ResolveSpec(phase.EpicInfo{ID: r.ID, Title: r.Title, Metadata: r.Metadata})
				if err != nil {
					return "", err
				}
				if selected != "" && selected != slug {
					return "", termsafe.NewFailure("step belongs to another spec", "rerun with --spec "+slug)
				}
				selected = slug
				break
			}
			id = recordParent(*r)
		}
		if store.Epic == "" {
			return "", actorFailure("target has no spec epic")
		}
	}
	if selected == "" {
		kind, slug, _ := workspace.DetectWorktreeContext(cwd)
		if kind == "spec" {
			selected = slug
		}
		if selected == "" {
			branch, err := actorGit(cwd, "symbolic-ref", "--quiet", "--short", "HEAD")
			if err == nil && strings.HasPrefix(branch, "spec/") {
				selected = strings.TrimPrefix(branch, "spec/")
			}
		}
	}
	if selected == "" {
		return "", termsafe.NewFailure("select a spec outside a spec worktree", "rerun with --spec <id>")
	}
	if err := idvalidate.SpecID(selected); err != nil {
		return "", err
	}
	store.Spec = selected
	return selected, nil
}

// NoEpicFailure refuses an unapproved or unlabelled spec.
func NoEpicFailure(store *Store) error {
	recovery := "mindspec spec approve " + store.Spec + " for an unapproved spec; for a spec started by an older release, finish the spec with the release that started it"
	// Existing unlabelled items are not adopted by a scoped command.
	for _, r := range store.keyed {
		if r != nil && r.Type == "epic" {
			recovery = "finish the spec with the release that started it"
		}
	}
	return termsafe.NewFailure(fmt.Sprintf("no epic found for spec %s", store.Spec), recovery)
}
