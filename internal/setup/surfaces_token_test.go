package setup

import (
	"crypto/sha256"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/testroot"
	pluginmindspec "github.com/mrmaxsteel/mindspec/plugins/mindspec"
)

// Read source files so an edit cannot hide behind an embedded copy.
func s135SurfaceFiles(t *testing.T, root string, goFiles bool) map[string]string {
	t.Helper()
	out := map[string]string{}
	dirs := []string{"plugins/mindspec", "project-docs/user"}
	if goFiles {
		dirs = append(dirs, "cmd", "internal")
	}
	for _, dir := range dirs {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "historical_skills" || d.Name() == "historical_workflows" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			if strings.HasSuffix(path, ".go") {
				if !goFiles {
					return nil
				}
				f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
				if err != nil {
					return err
				}
				out[filepath.ToSlash(rel)] = strings.Join(surfaceRefGoLiterals(f), "\n")
			} else if dir == "plugins/mindspec" || dir == "project-docs/user" {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				out[filepath.ToSlash(rel)] = string(data)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if goFiles {
		for _, rel := range []string{"internal/rules/rules.yaml", ".mindspec/domains/workflow/interfaces.md"} {
			data, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil {
				t.Fatal(err)
			}
			out[rel] = string(data)
		}
	}
	return out
}

func s135Scan(files map[string]string, pattern *regexp.Regexp) []string {
	var hits []string
	for path, text := range files {
		for _, unit := range s135Units(text) {
			for _, hit := range pattern.FindAllString(unit, -1) {
				hits = append(hits, path+": "+hit)
			}
		}
	}
	sort.Strings(hits)
	return hits
}

func TestS135NoPanelRecover(t *testing.T) {
	s135NoText(t, `(?i)\bpanel\s+recover\b`, "panel recover")
}
func TestS135NoOutputChannel(t *testing.T) {
	s135NoText(t, `(?i)\boutput\s+channel\b`, "output channel")
}
func s135NoText(t *testing.T, expression, wrong string) {
	t.Helper()
	pattern := regexp.MustCompile(expression)
	if len(s135Scan(map[string]string{"fixture": strings.ToUpper(wrong)}, pattern)) != 1 {
		t.Fatal("scan missed the planted text")
	}
	files := s135SurfaceFiles(t, testroot.Root(t), true)
	if len(files) == 0 {
		t.Fatal("surface set is empty")
	}
	for _, hit := range s135Scan(files, pattern) {
		t.Error(hit)
	}
}

func s135Paragraphs(text string) []string {
	text = strings.ReplaceAll(text, "\\\n", " ")
	paragraphs := regexp.MustCompile(`\n\s*\n`).Split(text, -1)
	for i := range paragraphs {
		paragraphs[i] = strings.Join(strings.Fields(paragraphs[i]), " ")
	}
	return paragraphs
}

// Keep code spans and prose sentences separate. Join wrapped command lines.
func s135Units(text string) []string {
	var units []string
	for _, paragraph := range s135Paragraphs(text) {
		for i, span := range strings.Split(paragraph, "`") {
			sentences := []string{span}
			if i%2 == 0 {
				sentences = regexp.MustCompile(`[.!?](?:\s+|$)`).Split(span, -1)
			}
			for _, sentence := range sentences {
				// A second command cannot supply flags to the first command.
				start := 0
				for _, command := range regexp.MustCompile(`(?i)\bmindspec\s+`).FindAllStringIndex(sentence, -1) {
					units = append(units, sentence[start:command[0]])
					start = command[0]
				}
				units = append(units, sentence[start:])
			}
		}
	}
	return units
}

func s135SubmitProblems(text string) []string {
	var problems []string
	for _, unit := range s135Units(text) {
		lower := strings.ToLower(unit)
		commands := regexp.MustCompile(`\b(?:panel\s+)?submit\b`).FindAllStringIndex(lower, -1)
		for i, command := range commands {
			end := len(lower)
			if i+1 < len(commands) {
				end = commands[i+1][0]
			}
			line := lower[command[0]:end]
			if strings.Contains(line, "--lease") && regexp.MustCompile(`--(?:commit|record|artifact)\b`).MatchString(line) {
				problems = append(problems, "agent result uses lease: "+line)
			}
			if regexp.MustCompile(`^panel\s+submit\s+--file\b`).MatchString(line) && !regexp.MustCompile(`--token\s+-(?:\s|$)`).MatchString(line) {
				problems = append(problems, "slot submission has no stdin token: "+line)
			}
		}
	}
	return problems
}

func s135LoopProblems(body string) []string {
	var problems []string
	start := strings.Index(body, "3. ")
	end := strings.Index(body, "4. ")
	if start < 0 || end <= start {
		return []string{"step 3 is missing"}
	}
	step := strings.Join(strings.Fields(body[start:end]), " ")
	for _, required := range []string{
		"After the agent returns, run `mindspec next-action`.",
		"Do not run `submit` for the agent",
		"never give `--lease` to `submit` for an agent step",
		"The agent submits its own result with its submission token",
		"through its tool call or `submit <step> --token -`",
		"If the step is closed, go to the next action",
		"For an implement, fix or record step, send the agent back with the same submission token while the lease is current",
		"After the lease ends, run the action's `claim` again and give the agent the new token",
		"For a review-slot action, run the action's `claim` if the lease ended, then run its `launch` argv",
		"For a harness slot, give the agent the token that `launch` printed",
		"For a process slot, `launch` runs the agent again, and there is no token to pass",
		"For a decision step, run the `submit --answer` argv that `next-action` prints",
	} {
		if !strings.Contains(step, required) {
			problems = append(problems, "step 3 misses: "+required)
		}
	}
	if strings.Contains(step, "lease token") {
		problems = append(problems, "step 3 names a lease token")
	}
	// Refuse an added loop submission even if the required refusal is retained.
	remainder := step
	for _, allowed := range []string{
		"Do not run `submit` for the agent",
		"never give `--lease` to `submit` for an agent step",
		"through its tool call or `submit <step> --token -`",
		"run the `submit --answer` argv",
	} {
		remainder = strings.Replace(remainder, allowed, "", 1)
	}
	if regexp.MustCompile(`(?i)\bsubmit\b`).MatchString(remainder) {
		problems = append(problems, "step 3 runs agent submit")
	}
	start2 := strings.Index(body, "2. ")
	if start2 < 0 || start2 >= start || !strings.Contains(strings.Join(strings.Fields(body[start2:start]), " "), "then the submission token (the last line)") {
		problems = append(problems, "step 2 must name the submission token as the last line")
	}
	if start2 < 0 || start2 >= start || !strings.Contains(body[start2:start], "Keep both tokens.") {
		problems = append(problems, "step 2 must keep both tokens")
	}
	claim := strings.Index(body, "run its `claim` argv")
	launch := strings.Index(body, "If it has a `launch` argv, run it next")
	brief := strings.Index(body, "Run the `brief` argv when present")
	if claim < 0 || launch < claim || brief < launch {
		problems = append(problems, "step 2 must run claim, launch, brief")
	}
	if !strings.Contains(body, "submission token only in its prompt") {
		problems = append(problems, "step 2 must pass the token only in the prompt")
	}
	return problems
}

func TestS135SubmitRoutesScan(t *testing.T) {
	for _, wrong := range []string{
		"mindspec submit <step> --lease <token> --commit <oid>",
		"mindspec submit <step> --lease-file <path> --record <path>",
		"mindspec submit <step> --lease - --artifact <path>",
		"mindspec panel submit --file <path>",
		"mindspec submit <step>\n--lease -\n--commit <oid>",
		"mindspec panel\nsubmit --file <path>",
		"`mindspec panel submit --file <path>` and `submit <step> --token -`.",
		"mindspec panel\nsubmit --file <path>. Then submit <step> --token -.",
		"`panel submit --file <path>; panel submit --file <path> --token -`",
	} {
		if len(s135SubmitProblems(wrong)) == 0 {
			t.Errorf("scan missed %q", wrong)
		}
	}
	for _, right := range []string{
		"mindspec panel\nsubmit --file <path>\n--token -",
		"`mindspec submit <step> --lease -` and `submit <step> --commit <oid>`.",
		"mindspec submit <step> --lease -. Then submit <step> --record <path>.",
	} {
		if problems := s135SubmitProblems(right); len(problems) != 0 {
			t.Errorf("scan joined separate commands in %q: %v", right, problems)
		}
	}
	root := testroot.Root(t)
	for path, text := range s135SurfaceFiles(t, root, false) {
		for _, problem := range s135SubmitProblems(text) {
			t.Errorf("%s: %s", path, problem)
		}
	}
	for _, name := range []string{"ms-bead-impl", "ms-bead-fix", "ms-bead-cycle", "ms-panel-tally", "ms-spec-autopilot"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root, "plugins/mindspec/skills", name, "SKILL.md"))
			if err != nil {
				t.Fatal(err)
			}
			body := string(data)
			for _, problem := range s135LoopProblems(body) {
				t.Error(problem)
			}
			for wrong, replacement := range map[string]string{
				"submission token": "lease token", "then run its `launch` argv": "then run its `brief` argv",
				"After the lease ends, run the action's `claim`": "After the lease ends, run the action's `brief`",
				"Do not\n   run `submit` for the agent":          "Now run `submit` for the agent",
				"submission token (the last line)":               "submission token",
				"Keep both tokens.":                              "",
			} {
				changed := strings.ReplaceAll(body, wrong, replacement)
				if changed == body || len(s135LoopProblems(changed)) == 0 {
					t.Errorf("loop scan missed mutation %q", wrong)
				}
			}
			wrongPanel := strings.Replace(body, "Keep both tokens.", "Keep both tokens. The agent runs `mindspec panel submit --file <path>`.", 1)
			if wrongPanel == body || len(s135SubmitProblems(wrongPanel)) == 0 {
				t.Error("scan missed the tokenless step-2 panel command")
			}
			for _, instruction := range []string{
				"Otherwise run `mindspec submit <step> --token -` for the agent with its token.",
				"Run `mindspec submit <step> --token -` for the agent with its token.",
				"Also run `mindspec submit <step> --token -` for the agent with its token.",
				"Also run `mindspec\n   submit <step> --token -` for the agent with its token.",
				"Run mindspec submit <step> --token - for the agent.",
				"Run the submit command for the agent.",
				"Use `submit --answer` for the agent.",
				"Then submit for the agent yourself with mindspec submit <step> --token -.",
				"Call mindspec submit <step> --token - for the agent.",
				"Invoke mindspec submit <step> --token - for the agent.",
				"Execute mindspec submit impl --token - for the agent.",
				"Then submit the result for the agent with its token.",
			} {
				end := strings.Index(body, "4. ")
				wrong := body[:end] + instruction + "\n" + body[end:]
				if !strings.Contains(strings.Join(s135LoopProblems(wrong), "\n"), "step 3 runs agent submit") {
					t.Errorf("loop scan missed added instruction %q", instruction)
				}
			}
		})
	}
}

func TestS135NoCompleteCheckInGuides(t *testing.T) {
	pattern := regexp.MustCompile("(?i)mindspec\\s+complete[^\\n`]*--check")
	for _, wrong := range []string{"mindspec complete <work> --check", "mindspec\ncomplete <work>\n--check"} {
		if len(s135Scan(map[string]string{"fixture": wrong}, pattern)) != 1 {
			t.Fatalf("scan missed planted command %q", wrong)
		}
	}
	files := map[string]string{}
	for path, text := range s135SurfaceFiles(t, testroot.Root(t), false) {
		if strings.HasPrefix(path, "project-docs/user/") {
			files[path] = strings.ReplaceAll(text, "\\\n", " ")
		}
	}
	if len(files) == 0 {
		t.Fatal("guide set is empty")
	}
	for _, hit := range s135Scan(files, pattern) {
		t.Error(hit)
	}
}

func TestS135ScanScope(t *testing.T) {
	for _, row := range []struct{ pattern, right string }{
		{`(?i)\bpanel\s+recover\b`, "The panel. Recover the file."},
		{`(?i)\boutput\s+channel\b`, "Check the output. Channel the result."},
		{"(?i)mindspec\\s+complete[^\\n`]*--check", "mindspec complete <work>. Use --check next."},
		{"(?i)mindspec\\s+complete[^\\n`]*--check", "`mindspec complete <work>` with `--check`"},
		{"(?i)mindspec\\s+complete[^\\n`]*--check", "`mindspec complete <work>; mindspec other --check`"},
	} {
		if hits := s135Scan(map[string]string{"fixture": row.right}, regexp.MustCompile(row.pattern)); len(hits) != 0 {
			t.Errorf("scan joined separate commands or sentences in %q: %v", row.right, hits)
		}
	}
}

func TestS135SetupRefreshPre135(t *testing.T) {
	// Isolate setup from all tracker executables. Only git is available on PATH.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	root := t.TempDir()
	wanted := pluginmindspec.SkillFiles()
	for name, digest := range s135PriorDigests {
		var prior []byte
		var rel string
		if name == "ms-panel.js" {
			prior, err = historicalWorkflowsFS.ReadFile("historical_workflows/ms-panel.premerge.js")
			rel = ".claude/workflows/ms-panel.js"
			wanted[name] = pluginmindspec.WorkflowFiles()[name]
		} else {
			prior, err = historicalSkillsFS.ReadFile("historical_skills/" + name + ".pre135.md")
			rel = ".claude/skills/" + name + "/SKILL.md"
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(prior)); got != digest {
			t.Fatalf("%s: prior content digest differs", name)
		}
		if string(prior) == wanted[name] {
			t.Fatalf("%s: refresh would be a no-op", name)
		}
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, prior, 0644); err != nil {
			t.Fatal(err)
		}
	}
	result, err := RunClaude(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.BeadsRan {
		t.Fatal("setup must not run a tracker")
	}
	if len(result.Notices) != 0 {
		t.Fatalf("unmodified install has notices: %v", result.Notices)
	}
	for name := range s135PriorDigests {
		rel := ".claude/skills/" + name + "/SKILL.md"
		if name == "ms-panel.js" {
			rel = ".claude/workflows/ms-panel.js"
		}
		if !containsPath(result.Refreshed, rel) {
			t.Errorf("%s was not refreshed", rel)
		}
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != wanted[name] {
			t.Errorf("%s does not match shipped content", rel)
		}
	}
}

var s135PriorDigests = map[string]string{
	"ms-bead-impl":         "2621b295120ee86317af2fc82525807852d4e938074801d3bff8ef04ef7431b3",
	"ms-bead-fix":          "16975c598c31b35f89848099650bb68f0c479169c521b312bf06a83de39a3aa8",
	"ms-bead-cycle":        "5c75df607942fcd99b115d89e8f901a5dfc8e6189b1c735260be0dea89b48b87",
	"ms-panel-tally":       "4be82f3d41288c895a0887adf8a007fbdf08400f1ecff2f30a1b42d53732b248",
	"ms-spec-autopilot":    "93246fd9dd3d3ccb2d8e54647e565816bfde4e630a582788e57bde820bda23a9",
	"ms-panel-run":         "60a9a06631507d7f7c57f761a4030a6c3fbda01c9196c36cd4ed96078153042b",
	"ms-spec-final-review": "d74519010b136c6ab89de492491ec1d963d762d34bc202c9bff23d3e6fd9a3fd",
	"ms-panel.js":          "abdb5de7e352ab40cdc0f4e91b32a5d9b6f49d078c73d48aa07f41990ff1cdb6",
}

// Read the installed skills from a fresh setup target, not a stale repository copy.
func s135InstalledSkills(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := installSkills(dir, ".claude/skills", skillFiles(), false, &Result{}); err != nil {
		t.Fatal(err)
	}
	return dir
}
