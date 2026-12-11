package phase

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

// ErrNoEpicForSpec marks a successful lookup with no matching epic.
var ErrNoEpicForSpec = errors.New("no epic found for spec")

// Cache memoizes bd subprocess results within a single CLI invocation.
//
// Lifetime: ONE Cache MUST be created per cobra RunE (or top-level entrypoint)
// and threaded through the resolve / phase / instruct / state call stack. Never
// store a Cache in a package-level variable — bd state can be mutated by other
// processes and the cache has no invalidation hook.
//
// Safety: methods are safe for sequential use; the embedded sync.Mutex allows
// concurrent reads from goroutines if the CLI ever fans out work.
//
// Error policy: scoped spec-resolution errors are memoized. I/O errors are
// not memoized. A transient bd failure does not poison subsequent attempts. "Not found"
// (successful query, zero matches) IS memoized as a sentinel — a present
// map entry with an empty/nil value.
//
// Nil receivers: every method accepts a nil *Cache and falls back to a direct
// bd call without memoization. This lets call sites be cache-aware without
// nil checks; the legacy non-cache wrappers also exploit this.
type Cache struct {
	mu       sync.Mutex
	root     string
	uncached bool

	// Whole-list memoization.
	epicsAll         []EpicInfo
	epicsAllLoaded   bool
	openAll          []ChildInfo
	openAllLoaded    bool
	recordsAll       []ChildInfo
	recordsAllLoaded bool
	recordsScope     string

	// Per-key memoization. Presence of the map key means "looked up successfully".
	// I/O errors are never stored. specErrors stores data-resolution refusals.
	epicByID   map[string]*EpicInfo   // epicID → bd show result; nil pointer = "looked up, not found"
	children   map[string][]ChildInfo // epicID → fetchChildren result
	specErrors map[string]error
	specToEpic map[string]string // specID → epicID; "" = looked up, not found
}

// NewCache constructs an empty Cache. Callers should create one per cobra RunE
// invocation and thread it through the resolve/phase/instruct/state stack.
func NewCache() *Cache {
	return &Cache{
		epicByID:   make(map[string]*EpicInfo),
		children:   make(map[string][]ChildInfo),
		specToEpic: make(map[string]string),
		specErrors: make(map[string]error),
	}
}

// WithRoot sets the repository context, clears cached reads if a set root changes, and returns the receiver.
// An empty root keeps the current context.
// A nil receiver returns a context holder that does not cache tracker reads.
func (c *Cache) WithRoot(root string) *Cache {
	if c == nil {
		return &Cache{root: root, uncached: true}
	}
	c.mu.Lock()
	if root != "" {
		if c.root != "" && c.root != root {
			c.epicsAll, c.epicsAllLoaded = nil, false
			c.openAll, c.openAllLoaded = nil, false
			c.recordsAll, c.recordsAllLoaded = nil, false
			clear(c.epicByID)
			clear(c.children)
			clear(c.specErrors)
			clear(c.specToEpic)
		}
		c.root = root
	}
	c.mu.Unlock()
	return c
}

func (c *Cache) repositoryRoot() (string, error) {
	if c != nil {
		c.mu.Lock()
		root := c.root
		c.mu.Unlock()
		if root != "" {
			return root, nil
		}
	}
	// Legacy callers have no repository context.
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	root, err := workspace.FindRoot(cwd)
	if errors.Is(err, workspace.ErrNoRoot) {
		return "", nil
	}
	return root, err
}

// AllEpics returns every epic (open + in_progress + closed) from bd in a single
// `bd list --type=epic --status=open,in_progress,closed -n 0` call. On error,
// nothing is memoized so the next call retries.
func (c *Cache) AllEpics() ([]EpicInfo, error) {
	if c == nil || c.uncached {
		return fetchAllEpics()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epicsAllLoaded {
		return c.epicsAll, nil
	}
	epics, err := fetchAllEpics()
	if err != nil {
		return nil, err
	}
	c.epicsAll = epics
	c.epicsAllLoaded = true
	return epics, nil
}

// ActiveEpics filters AllEpics to open + in_progress in-process. No extra bd call.
func (c *Cache) ActiveEpics() ([]EpicInfo, error) {
	epics, err := c.AllEpics()
	if err != nil {
		return nil, err
	}
	out := make([]EpicInfo, 0, len(epics))
	for _, e := range epics {
		switch strings.ToLower(strings.TrimSpace(e.Status)) {
		case "open", "in_progress":
			out = append(out, e)
		}
	}
	return out, nil
}

// OpenBeads returns EVERY open/in_progress issue in the tracker — all
// parents, all types — from a single global
// `bd list --status=open,in_progress -n 0` call, memoized for the cache's
// lifetime. Each item carries its Parent so callers can attribute it to an
// owning epic in-process (the lifecycle aggregate scan's stale-OPEN leg,
// spec 119 final-review r2 F1/G3: candidates must be found REGARDLESS of
// the parent epic's status, without a per-epic children query). On error,
// nothing is memoized so the next call retries.
func (c *Cache) OpenBeads() ([]ChildInfo, error) {
	if c == nil || c.uncached {
		return fetchOpenBeads()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.openAllLoaded {
		return c.openAll, nil
	}
	open, err := fetchOpenBeads()
	if err != nil {
		return nil, err
	}
	c.openAll = open
	c.openAllLoaded = true
	return open, nil
}

// allRecords caches a record snapshot, including closed records, for one scope.
// Read and parse errors are not cached.
func (c *Cache) allRecords(spec ...string) ([]ChildInfo, error) {
	scope := strings.Join(spec, "")
	fetch := func() ([]ChildInfo, error) {
		args := []string{"--all", "-n", "0"}
		if scope != "" {
			args = append(args, "--label", "spec:"+scope)
		}
		data, err := listJSONFn(args...)
		if err != nil {
			return nil, err
		}
		var records []ChildInfo
		if err = json.Unmarshal(data, &records); err != nil {
			return nil, err
		}
		return records, nil
	}
	if c == nil || c.uncached {
		return fetch()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.recordsAllLoaded && c.recordsScope == scope {
		return c.recordsAll, nil
	}
	records, err := fetch()
	if err != nil {
		return nil, err
	}
	c.recordsAll, c.recordsAllLoaded, c.recordsScope = records, true, scope
	return records, nil
}

// FindEpic returns the EpicInfo for an exact epic ID, fetching via `bd show`
// once per ID per cache. Returns (nil, nil) if successfully looked up but not
// found. On bd error, returns the error and does NOT memoize.
//
// This is the unification point for the three call sites that today each issue
// their own `bd show <epicID> --json`: readStoredPhase, hasDoneMarker,
// queryEpicStatus. Cache-aware variants of those helpers call FindEpic and
// read the relevant field off the returned *EpicInfo instead of re-fetching.
func (c *Cache) FindEpic(epicID string) (*EpicInfo, error) {
	if c == nil || c.uncached {
		return fetchEpic(epicID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.epicByID[epicID]; ok {
		return e, nil
	}
	epic, err := fetchEpic(epicID)
	if err != nil {
		return nil, err
	}
	c.epicByID[epicID] = epic // nil pointer memoizes "looked up, not found"
	return epic, nil
}

// GetChildren returns all children (any status) of an epic via a single
// `bd list --parent <epicID> --status=<bead.AllStatuses> -n 0` call,
// memoized per epicID. The status set covers built-ins (open, in_progress,
// blocked, closed) plus project custom statuses, matching advanceState.
// Callers that only want a subset (e.g. in_progress for
// FindActiveBeadForEpicWithCache) filter the returned slice in-process.
func (c *Cache) GetChildren(epicID string) ([]ChildInfo, error) {
	if c == nil || c.uncached {
		return fetchChildren(epicID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if kids, ok := c.children[epicID]; ok {
		return kids, nil
	}
	kids, err := fetchChildren(epicID)
	if err != nil {
		return nil, err
	}
	c.children[epicID] = kids
	return kids, nil
}

// FindEpicBySpecID resolves a spec ID to its epic ID using AllEpics + the
// full-ID resolver. It checks all epics, including closed epics, before caching.
func (c *Cache) FindEpicBySpecID(specID string) (string, error) {
	if c != nil && !c.uncached {
		c.mu.Lock()
		if err, ok := c.specErrors[specID]; ok {
			c.mu.Unlock()
			return "", err
		}
		if eid, ok := c.specToEpic[specID]; ok {
			c.mu.Unlock()
			if eid == "" {
				return "", fmt.Errorf("%w %s", ErrNoEpicForSpec, idrender.Spec(specID))
			}
			return eid, nil
		}
		c.mu.Unlock()
	}
	epics, err := c.AllEpics()
	if err != nil {
		return "", err
	}
	var matches []string
	var resolutionErr error
	for _, epic := range epics {
		derived, err := ResolveSpec(epic)
		if err != nil {
			legacy, _ := legacySpecID(epic)
			if titleSpecID(epic.Title) == specID || legacy == specID || epic.Metadata["spec_id"] == specID {
				resolutionErr = err
			}
			continue
		}
		if derived == specID && idvalidate.BeadID(epic.ID) == nil {
			matches = append(matches, epic.ID)
		}
	}
	if len(matches) > 1 {
		resolutionErr = fmt.Errorf("%w: multiple epics resolve to spec %s: %s; keep one epic bound to this spec\nrecovery: bd show %s --json", ErrSpecResolution, idrender.Spec(specID), strings.Join(matches, ", "), idrender.Bead(matches[0]))
	}
	if resolutionErr != nil {
		if c != nil && !c.uncached {
			c.mu.Lock()
			c.specErrors[specID] = resolutionErr
			c.mu.Unlock()
		}
		return "", resolutionErr
	}
	if len(matches) == 1 {
		if c != nil && !c.uncached {
			c.mu.Lock()
			c.specToEpic[specID] = matches[0]
			c.mu.Unlock()
		}
		return matches[0], nil
	}
	if c != nil && !c.uncached {
		c.mu.Lock()
		c.specToEpic[specID] = "" // memoize the not-found
		c.mu.Unlock()
	}
	return "", fmt.Errorf("%w %s", ErrNoEpicForSpec, idrender.Spec(specID))
}

// FetchChildren returns all children (any status) of an epic via a single
// uncached `bd list --parent <epicID> --status=<AllStatuses> -n 0` call — the
// exact query Cache.GetChildren memoizes, but WITHOUT memoization so a caller
// that must observe bd state mutated mid-invocation always reads fresh. This is
// the exported seam complete.Run uses for its post-close children read (the
// state advance runs after `bd close` mutates the child set, so a memoized read
// would be stale). Callers that want per-invocation memoization must use
// Cache.GetChildren instead.
func FetchChildren(epicID string) ([]ChildInfo, error) {
	return fetchChildren(epicID)
}

// --- Package-private bd-touching helpers ---
//
// These are the single source of truth for bd invocations used by the cache
// and the wrapper functions. They go through listJSONFn / runBDFn so test
// stubs (SetListJSONForTest / SetRunBDForTest) continue to work.

// fetchAllEpics issues a single `bd list --type=epic --status=open,in_progress,closed -n 0 --json`.
// The status list is pinned explicitly because `bd list` defaults to open only
// and `-n 0` is required to avoid the default --limit=50 silently truncating.
func fetchAllEpics() ([]EpicInfo, error) {
	out, err := listJSONFn("--type=epic", "--status=open,in_progress,closed", "-n", "0")
	if err != nil {
		return nil, fmt.Errorf("bd list --type=epic failed: %w", err)
	}
	var epics []EpicInfo
	if err := json.Unmarshal(out, &epics); err != nil {
		return nil, fmt.Errorf("parse epics: %w", err)
	}
	return epics, nil
}

// fetchChildren issues a single `bd list --parent <id> --status=<AllStatuses> -n 0 --json`.
//
// The status set is the full bead.AllStatuses breadth — built-ins
// (open, in_progress, blocked, closed) plus every project custom status —
// matching the advanceState/queryAllChildren view in complete.go, so a
// `blocked` or custom-status child is not silently dropped from the cache
// before DerivePhaseFromChildren sees it (ADR-0023 counts blocked children).
//
// CRITICAL: this stays a SINGLE comma-joined `--status=` call (not one bd call
// per status) to preserve the GetChildren single-call contract and keep
// TestCache_GetChildren_MemoizesPerEpic green (exactly one listJSON call per
// epic). The root is resolved from cwd here without changing the public
// GetChildren(epicID) signature; if root resolution fails it degrades to ""
// and bead.AllStatuses("") still returns the built-ins (which include blocked).
func fetchChildren(epicID string) ([]ChildInfo, error) {
	// Gate-all-ids (ADR-0042 §1, round 8/9): epicID feeds a
	// `bd list --parent` argv build directly — bd ids are agent-writable
	// (bd create --force --id=<arbitrary> proven unsafe), so it is
	// validated BEFORE any bd spawn, ZERO bd argv on a malformed id.
	if err := idvalidate.BeadID(epicID); err != nil {
		return nil, fmt.Errorf("invalid epic id %s: %w", idrender.Bead(epicID), err)
	}
	root := ""
	if cwd, err := os.Getwd(); err == nil {
		if r, err := workspace.FindRoot(cwd); err == nil {
			root = r
		}
	}
	statusArg := "--status=" + strings.Join(bead.AllStatuses(root), ",")
	out, err := listJSONFn("--parent", epicID, statusArg, "-n", "0")
	if err != nil {
		return nil, fmt.Errorf("bd list --parent failed: %w", err)
	}
	var children []ChildInfo
	if err := json.Unmarshal(out, &children); err != nil {
		return nil, fmt.Errorf("parse children: %w", err)
	}
	return children, nil
}

// fetchOpenBeads issues the single global
// `bd list --status=open,in_progress -n 0 --json` behind Cache.OpenBeads.
// The status pair is exactly the stale-OPEN candidate set (open +
// in_progress built-ins); `-n 0` avoids the default --limit=50 truncation.
func fetchOpenBeads() ([]ChildInfo, error) {
	out, err := listJSONFn("--status=open,in_progress", "-n", "0")
	if err != nil {
		return nil, fmt.Errorf("bd list --status=open,in_progress failed: %w", err)
	}
	var items []ChildInfo
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, fmt.Errorf("parse open issues: %w", err)
	}
	return items, nil
}

// fetchEpic issues a `bd show <id> --json`. Returns (nil, nil) for "not found".
func fetchEpic(epicID string) (*EpicInfo, error) {
	// Gate-all-ids (ADR-0042 §1, round 9): epicID feeds a `bd show` argv
	// build directly — validate BEFORE any bd spawn.
	if err := idvalidate.BeadID(epicID); err != nil {
		return nil, fmt.Errorf("invalid epic id %s: %w", idrender.Bead(epicID), err)
	}
	out, err := runBDFn("show", epicID, "--json")
	if err != nil {
		return nil, err
	}
	var items []EpicInfo
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	return &items[0], nil
}
