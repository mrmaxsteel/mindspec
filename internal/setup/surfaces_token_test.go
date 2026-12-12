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

// Keep each occurrence through its code span or prose sentence.
func s135PanelInventory(files map[string]string) []string {
	var entries []string
	for path, text := range files {
		for _, paragraph := range s135Paragraphs(text) {
			for i, span := range strings.Split(paragraph, "`") {
				spans := []string{span}
				if i%2 == 0 {
					spans = regexp.MustCompile(`[.!?](?:\s+|$)`).Split(span, -1)
				}
				for _, command := range spans {
					for _, hit := range regexp.MustCompile(`(?i)\b(?:mindspec\s+)?panel\s+submit\b`).FindAllStringIndex(command, -1) {
						entries = append(entries, path+": "+strings.TrimSpace(command[hit[0]:]))
					}
				}
			}
		}
	}
	sort.Strings(entries)
	return entries
}

var s135PanelGolden = []string{
	"plugins/mindspec/README.md: mindspec panel submit --file <path> --token -",
	"plugins/mindspec/skills/ms-panel-run/SKILL.md: mindspec panel submit --file <path> --token -",
	"plugins/mindspec/skills/ms-spec-final-review/SKILL.md: mindspec panel submit --file <path> --token -",
	"plugins/mindspec/workflows/ms-panel.js: mindspec panel submit\", ]; const [CREATE, VERIFY, TALLY, LAUNCH, CHECKOUT, PROMPT, SUBMIT] = ALLOWED_CLI;",
	"project-docs/user/guides/autonomy.md: panel submit --file <path> --token -",
	"project-docs/user/guides/review-panels.md: mindspec panel submit --file <absolute-attempt-path>/verdict.json --token -",
	"project-docs/user/guides/review-panels.md: mindspec panel submit --file <absolute-slot-dir>/attempt-1/verdict.json --token - # Process slot: mindspec panel launch <slug> R2",
}

func s135InventoryProblems(files map[string]string) []string {
	counts := map[string]int{}
	for _, entry := range s135PanelGolden {
		counts[entry]--
	}
	for _, entry := range s135PanelInventory(files) {
		counts[entry]++
	}
	var problems []string
	for entry, count := range counts {
		if count != 0 {
			problems = append(problems, fmt.Sprintf("panel inventory differs (%+d): %s", count, entry))
		}
	}
	sort.Strings(problems)
	return problems
}

func s135PanelTokenProblems(text string) []string {
	var problems []string
	for _, unit := range s135Units(text) {
		commands := regexp.MustCompile(`(?i)\bpanel\s+submit\b`).FindAllStringIndex(unit, -1)
		for n, command := range commands {
			end := len(unit)
			if n+1 < len(commands) {
				end = commands[n+1][0]
			}
			entry := unit[command[0]:end]
			file, token := false, false
			fields := strings.Fields(entry)
			for i, field := range fields {
				file = file || field == "--file" || strings.HasPrefix(field, "--file=")
				token = token || field == "--token=-" || (field == "--token" && i+1 < len(fields) && fields[i+1] == "-")
			}
			if file && !token {
				problems = append(problems, "slot submission has no stdin token: "+entry)
			}
		}
	}
	return problems
}

func s135SubmitProblems(text string) []string {
	problems := s135PanelTokenProblems(text)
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
		}
	}
	return problems
}

const s135Step2 = "2. " +
	"For each entry in `actions`, run its `claim` argv (`mindspec lease <step>`). " +
	"If it has a `launch` argv, run it next. " +
	"A review-slot claim prints the generation, then the lease token. " +
	"It prints no submission token. " +
	"A harness slot gets its submission token from `launch`; a process slot runs its agent there and has no `brief` or `submit` argv. " +
	"For implement, fix or record steps, `claim` prints the generation, then the lease token, then the submission token (the last line). " +
	"Keep both tokens. " +
	"Run the `brief` argv when present. " +
	"Start a fresh agent with its output and the submission token only in its prompt. " +
	"If the `brief` argv exits non-zero, start no agent and follow the `mindspec instruct` rules. " +
	"Use the lease token on stdin for `mindspec lease <step> --renew --lease -` or `mindspec lease <step> --release --lease -`. " +
	"A decision has no lease or token; run its printed `submit --answer` argv."

const s135Step3 = "3. " +
	"After the agent returns, run `mindspec next-action`. " +
	"Do not run `submit` for the agent, and never give `--lease` to `submit` for an agent step. " +
	"The agent submits its own result with its submission token, through its tool call or `submit <step> --token -`. " +
	"If the step is closed, go to the next action. " +
	"If it is not closed, do the retry for the action. " +
	"For an implement, fix or record step, send the agent back with the same submission token while the lease is current. " +
	"After the lease ends, run the action's `claim` again and give the agent the new token. " +
	"For a review-slot action, run the action's `claim` if the lease ended, then run its `launch` argv. " +
	"For a harness slot, give the agent the token that `launch` printed. " +
	"For a process slot, `launch` runs the agent again, and there is no token to pass. " +
	"For a decision step, run the `submit --answer` argv that `next-action` prints."

func s135LoopProblems(body string) []string {
	var problems []string
	for number, canonical := range map[int]string{2: s135Step2, 3: s135Step3} {
		start := regexp.MustCompile(fmt.Sprintf(`(?m)^%d\. `, number)).FindStringIndex(body)
		if start == nil {
			problems = append(problems, fmt.Sprintf("step %d is missing", number))
			continue
		}
		rest := body[start[0]:]
		end := regexp.MustCompile(fmt.Sprintf(`(?m)^%d\. `, number+1)).FindStringIndex(rest)
		if end == nil {
			problems = append(problems, fmt.Sprintf("step %d has no end", number))
			continue
		}
		step := strings.Join(strings.Fields(rest[:end[0]]), " ")
		if step != canonical {
			problems = append(problems, fmt.Sprintf("step %d differs: %s", number, step))
		}
	}
	return problems
}

func TestS135SubmitRoutesScan(t *testing.T) {
	for _, wrong := range []string{
		"mindspec submit <step> --lease <token> --commit <oid>",
		"mindspec submit <step> --lease-file <path> --record <path>",
		"mindspec submit <step> --lease - --artifact <path>",
		"mindspec panel submit --file <path>",
		"mindspec panel submit <slug> --file <path>",
		"`mindspec panel submit my-panel --file <path>`",
		"mindspec panel submit --slot R1 --file <path>",
		"mindspec panel submit --round 2 --file <path>",
		"mindspec panel submit --spec demo --file /work/verdict.json",
		"mindspec panel submit --spec 1 --round 2 --slot R1 --file <path>",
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
	for _, right := range []string{
		"mindspec panel submit --file /x/submit/verdict.json --token -",
		"mindspec panel submit --file <path> --token=-",
	} {
		if problems := s135PanelTokenProblems(right); len(problems) != 0 {
			t.Errorf("token check refused %q: %v", right, problems)
		}
	}
	for _, entry := range s135PanelGolden {
		if problems := s135PanelTokenProblems(entry); len(problems) != 0 {
			t.Error(problems)
		}
	}
	root := testroot.Root(t)
	files := s135SurfaceFiles(t, root, false)
	for _, problem := range s135InventoryProblems(files) {
		t.Error(problem)
	}
	path := "plugins/mindspec/README.md"
	original := files[path]
	for _, changed := range []string{
		strings.Replace(original, "panel submit --file <path> --token -", "", 1),
		strings.Replace(original, "panel submit --file <path> --token -", "panel submit --token - --file <path>", 1),
		original + "\nRun `mindspec panel submit --file /extra --token -`.\n",
	} {
		files[path] = changed
		if changed == original || len(s135InventoryProblems(files)) == 0 {
			t.Error("inventory missed a removed, changed or added command")
		}
	}
	files[path] = strings.ReplaceAll(original, "panel submit --file", "panel\nsubmit   --file")
	if problems := s135InventoryProblems(files); len(problems) != 0 {
		t.Error(problems)
	}
	files[path] = original
	for path, text := range files {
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
			if problems := s135LoopProblems(strings.ReplaceAll(body, "Keep both tokens.", "Keep both\n   tokens.")); len(problems) != 0 {
				t.Error(problems)
			}
			for _, problem := range s135LoopProblems(body) {
				t.Error(problem)
			}
			for wrong, replacement := range map[string]string{
				"submission token": "lease token", "then run its `launch` argv": "then run its `brief` argv",
				"After the lease ends, run the action's `claim`": "After the lease ends, run the action's `brief`",
				"Do not\n   run `submit` for the agent":          "Now run `submit` for the agent",
				"submission token (the last line)":               "submission token",
				"Keep both tokens.":                              "",
				"for an agent step.":                             "for an agent step; give it `--token -` and run it yourself for the agent.",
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
				"Then resubmit the result for the agent with its token.",
				"See item 4. Then run `mindspec submit <step> --token -` for the agent.",
			} {
				end := regexp.MustCompile(`(?m)^4\. `).FindStringIndex(body)[0]
				wrong := body[:end] + instruction + "\n" + body[end:]
				if !strings.Contains(strings.Join(s135LoopProblems(wrong), "\n"), "step 3 differs:") {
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
