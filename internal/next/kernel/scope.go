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
			if branch, err := actorGit(cwd, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil && strings.HasPrefix(branch, "spec/") {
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
	if store.keyed[store.Epic] != nil {
		recovery = "finish the spec with the release that started it"
	}
	return termsafe.NewFailure(fmt.Sprintf("no epic found for spec %s", store.Spec), recovery)
}

// EnrolmentWitness applies the kernel rule without requiring a spec label.
func EnrolmentWitness(epic Record, rows []Record, dir string) (bool, error) {
	w := kernelid.Witnesses{Epic: epic.ID}
	_, w.RunPresent = epic.Metadata[KeyRun]
	subtree := Subtree(rows, epic.ID)
	for _, r := range rows {
		key := r.Key()
		tuple, parseErr := kernelid.Parse(key)
		have, ok, tupleErr := r.Tuple()
		if subtree[r.ID] && parseErr == nil && tuple.Epic == epic.ID && tupleErr == nil && ok && have == tuple {
			w.Keys = append(w.Keys, key)
		}
	}
	var err error
	if dir != "" {
		w.Orchestrated, err = kernelid.PanelOrchestrated(dir)
		if err != nil {
			return false, termsafe.NewWrappedFailure(err, fmt.Sprintf("read panel witnesses for spec %s: %s", filepath.Base(dir), err), "repair the named panel.json file, then rerun the command")
		}
	}
	enrolled, _ := kernelid.Enrolled(w)
	return enrolled, err
}

// checkMissingEpic needs epic-bound proof or a unique epic to end discovery.
func (store *Store) checkMissingEpic(uniqueEpic bool) error {
	dir, err := workspace.SpecDir(store.Root, store.Spec)
	if err != nil {
		return err
	}
	legacy := map[string]bool{}
	for _, epic := range store.index {
		if epic.Type != "epic" || store.Epic != "" && epic.ID != store.Epic {
			continue
		}
		// A panel proves spec enrolment, not this epic identity.
		enrolled, err := EnrolmentWitness(epic, store.index, "")
		if err != nil {
			return err
		}
		if enrolled {
			return nil
		}
		if uniqueEpic && epic.ID == store.Epic {
			return nil
		}
		legacy[epic.ID] = true
	}
	epics, err := store.list("list", "--type", "epic", "--all", "--json", "-n", "0")
	if err != nil {
		return err
	}
	for _, epic := range epics {
		id, err := phase.ResolveSpec(phase.EpicInfo{ID: epic.ID, Title: epic.Title, Metadata: epic.Metadata})
		if epic.Type != "epic" || err != nil || id != store.Spec {
			continue
		}
		var enrolled bool
		if legacy[epic.ID] {
			// The scoped snapshot checked its keys. Disk may still prove enrolment.
			enrolled, err = EnrolmentWitness(epic, store.index, dir)
		} else {
			enrolled, err = store.EpicWitness(epic, dir)
		}
		if err != nil {
			return err
		}
		if enrolled {
			store.keyed[epic.ID] = &epic
			store.Epic = epic.ID
			return NoEpicFailure(store)
		}
	}
	return nil
}

// EpicWitness reads descendants only if the epic and disk cannot decide enrolment.
func (store *Store) EpicWitness(epic Record, dir string) (bool, error) {
	rows, seen := []Record{epic}, map[string]bool{epic.ID: true}
	for i := 0; i < len(rows); i++ {
		if enrolled, err := EnrolmentWitness(epic, rows, dir); err != nil || enrolled {
			return enrolled, err
		}
		children, err := store.list("list", "--parent", rows[i].ID, "--all", "--json", "-n", "0")
		if err != nil {
			return false, err
		}
		for _, child := range children {
			if recordParent(child) == rows[i].ID && !seen[child.ID] {
				seen[child.ID] = true
				rows = append(rows, child)
			}
		}
	}
	return EnrolmentWitness(epic, rows, dir)
}

// needsClosedWitnesses checks whether an epic can still have closed witnesses.
func (store *Store) needsClosedWitnesses(rows []Record) (bool, error) {
	for _, r := range rows {
		if r.Type != "epic" || r.Status == "closed" {
			continue
		}
		dir := ""
		if id, err := phase.ResolveSpec(phase.EpicInfo{ID: r.ID, Title: r.Title, Metadata: r.Metadata}); err == nil {
			var err error
			dir, err = workspace.SpecDir(store.Root, id)
			if err != nil {
				return false, err
			}
		}
		if enrolled, err := EnrolmentWitness(r, rows, dir); err != nil || !enrolled {
			return !enrolled, err
		}
	}
	return false, nil
}
