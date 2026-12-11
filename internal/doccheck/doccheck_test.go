package doccheck

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// lessonsTemplate is printed whenever an entry breaks the contract, so the
// failure itself tells the writer what to produce. Keep it in sync with the
// parser below.
const lessonsTemplate = `**<one-line rule>**
- <commit/issue, consequence>
- 修复 commit：<hash, or 待定位/未修复>
- Done right: <correct example>
- Seen N× (YYYY-MM-DD[, YYYY-MM-DD...]).`

var (
	ruleLineRE = regexp.MustCompile(`^\*\*(.+)\*\*$`)
	seenLineRE = regexp.MustCompile(`^- Seen (\d+)× \((.+)\)\.$`)
	dateRE     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	linkRE     = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
	schemeRE   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
)

type lessonEntry struct {
	line    int
	rule    string
	bullets []string
}

func (e lessonEntry) violation() string {
	switch {
	case strings.TrimSpace(e.rule) == "":
		return "the bold rule line is empty"
	case len(e.bullets) != 4:
		return fmt.Sprintf("found %d bullet lines after the rule; want exactly 4", len(e.bullets))
	case strings.TrimSpace(strings.TrimPrefix(e.bullets[0], "- ")) == "" || !strings.HasPrefix(e.bullets[0], "- "):
		return "line 1 must start with \"- \" and name the commit/issue and its consequence"
	case !strings.HasPrefix(e.bullets[1], "- 修复 commit："):
		return "line 2 must start with \"- 修复 commit：\""
	case strings.TrimSpace(strings.TrimPrefix(e.bullets[1], "- 修复 commit：")) == "":
		return "line 2 is empty; write the hash, or 待定位/未修复"
	case !strings.HasPrefix(e.bullets[2], "- Done right: "):
		return "line 3 must start with \"- Done right: \""
	case strings.TrimSpace(strings.TrimPrefix(e.bullets[2], "- Done right: ")) == "":
		return "line 3 is empty; describe the correct example"
	}
	m := seenLineRE.FindStringSubmatch(e.bullets[3])
	if m == nil {
		return "line 4 must match \"- Seen N× (YYYY-MM-DD[, YYYY-MM-DD...]).\""
	}
	count, err := strconv.Atoi(m[1])
	if err != nil {
		return fmt.Sprintf("Seen count %q is not a number", m[1])
	}
	dates := strings.Split(m[2], ",")
	for _, date := range dates {
		date = strings.TrimSpace(date)
		if !dateRE.MatchString(date) {
			return fmt.Sprintf("invalid date %q in the Seen line", date)
		}
		if _, err := time.Parse("2006-01-02", date); err != nil {
			return fmt.Sprintf("invalid date %q in the Seen line", date)
		}
	}
	if count != len(dates) {
		return fmt.Sprintf("Seen count %d does not match the %d dates listed", count, len(dates))
	}
	return ""
}

func TestLessonsEntriesFollowTemplate(t *testing.T) {
	path := filepath.Join(repoRoot(t), "LESSONS.md")
	entries := parseLessonEntries(t, path)
	if len(entries) == 0 {
		t.Fatalf("%s: no lesson entries found; expected entries shaped like:\n%s", path, lessonsTemplate)
	}
	firstAt := make(map[string]int, len(entries))
	for _, entry := range entries {
		if violation := entry.violation(); violation != "" {
			t.Errorf("%s:%d: %s; expected:\n%s", path, entry.line, violation, lessonsTemplate)
		}
		if line, ok := firstAt[entry.rule]; ok {
			t.Errorf("%s:%d: rule already defined at line %d; update that entry instead of adding another", path, entry.line, line)
			continue
		}
		firstAt[entry.rule] = entry.line
	}
}

func TestAgentDocsLinksResolve(t *testing.T) {
	root := repoRoot(t)
	files := []string{
		filepath.Join(root, "AGENTS.md"),
		filepath.Join(root, "LESSONS.md"),
	}
	for _, pattern := range []string{"docs/*.md", "docs/design/*.md", "docs/specs/*.md", "docs/contracts/*.md"} {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		files = append(files, matches...)
	}
	for _, file := range files {
		rel, err := filepath.Rel(root, file)
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		inFence := false
		for lineNo, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				inFence = !inFence
				continue
			}
			if inFence {
				continue
			}
			for _, match := range linkRE.FindAllStringSubmatch(line, -1) {
				if target, ok := localLinkTarget(match[1]); ok {
					resolved := filepath.Clean(filepath.Join(filepath.Dir(file), target))
					if _, err := os.Stat(resolved); err != nil {
						t.Errorf("%s:%d: link target %q does not exist", rel, lineNo+1, match[1])
					}
				}
			}
		}
	}
}

func localLinkTarget(raw string) (string, bool) {
	target := strings.TrimSpace(raw)
	if space := strings.IndexAny(target, " \t"); space >= 0 {
		target = target[:space]
	}
	target = strings.Trim(target, "<>")
	if target == "" || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "//") || schemeRE.MatchString(target) {
		return "", false
	}
	target = strings.SplitN(target, "#", 2)[0]
	return target, target != ""
}

func parseLessonEntries(t *testing.T, path string) []lessonEntry {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	lines := strings.Split(string(data), "\n")
	var entries []lessonEntry
	inFence := false
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t\r")
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		match := ruleLineRE.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		entry := lessonEntry{line: i + 1, rule: match[1]}
		j := i + 1
		for j < len(lines) {
			next := strings.TrimRight(lines[j], " \t\r")
			if strings.TrimSpace(next) == "" {
				j++
				continue
			}
			if strings.HasPrefix(strings.TrimSpace(next), "```") || !strings.HasPrefix(next, "- ") {
				break
			}
			entry.bullets = append(entry.bullets, next)
			j++
		}
		entries = append(entries, entry)
		i = j - 1
	}
	return entries
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}
