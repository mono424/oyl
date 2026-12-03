package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain runs every test with the stub course guides in testdata/guides, so the
// tests need no course material.
func TestMain(m *testing.M) {
	if dir, err := filepath.Abs("testdata/guides"); err == nil {
		os.Setenv(guidesEnv, dir)
	}
	os.Exit(m.Run())
}

func TestCourseGuidesComeFromTheGuidesFolder(t *testing.T) {
	for _, f := range []*articleFormat{&twoPageFormat, &newsViewsFormat, &cs264Format, &cs264PaperFormat} {
		text, err := f.guideText()
		if err != nil || !strings.Contains(text, "Stub "+strings.TrimSuffix(f.GuideFile, ".md")) {
			t.Errorf("%s: %q, %v", f.Key, firstLine(text), err)
		}
	}
	if text, err := paperFormat.guideText(); err != nil || strings.Contains(text, "Stub") {
		t.Errorf("the general paper guide is built in: %v", err)
	}
	t.Setenv(guidesEnv, t.TempDir())
	if _, err := cs264Format.guideText(); err == nil || !strings.Contains(err.Error(), "cs264_guide.md") {
		t.Errorf("a missing course guide must say which file: %v", err)
	}
}

// realGuide reads a course guide from the private folder, for tests of its content.
func realGuide(t *testing.T, name string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home folder")
	}
	b, err := os.ReadFile(filepath.Join(home, ".config", "panel-loop", "guides", name))
	if err != nil {
		t.Skipf("the private course guide %s is not on this machine", name)
	}
	return string(b)
}
