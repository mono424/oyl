package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// Course guides hold course material: the professors' instructions, graded examples
// and their feedback. They are not in the repository and are read at run time from
// the guides folder ($PANEL_LOOP_GUIDES, else ~/.config/panel-loop/guides). The
// general paper guide (guide/paper_guide.md) is built in.

const guidesEnv = "PANEL_LOOP_GUIDES"

// The course guide each format reads, by file name.
const (
	twoPageGuideFile    = "course_guide.md"
	midtermGuideFile    = "midterm_guide.md"
	cs264GuideFile      = "cs264_guide.md"
	cs264PaperGuideFile = "cs264_paper_guide.md"
)

// guidesDir is where course guides are read from.
func guidesDir() string {
	if dir := os.Getenv(guidesEnv); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "panel-loop", "guides")
}

// courseGuide reads the course guide called name, or returns "" when it is not there.
func courseGuide(name string) string {
	dir := guidesDir()
	if dir == "" || name == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return string(b)
}

// guideText is the guide a format runs with: its built-in one, else its course guide.
func (f *articleFormat) guideText() (string, error) {
	if f.Guide != "" {
		return f.Guide, nil
	}
	if text := courseGuide(f.GuideFile); text != "" {
		return text, nil
	}
	return "", fmt.Errorf("the %s format needs its course guide %s: put it in %s (or set %s), or pass -guide FILE",
		f.Key, f.GuideFile, guidesDir(), guidesEnv)
}
