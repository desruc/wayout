package web

import (
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"
)

var (
	htmlInsertion = regexp.MustCompile(`\.innerHTML|\.outerHTML|insertAdjacentHTML|setHTMLUnsafe|document\.write|createContextualFragment|DOMParser`)
	remoteURL     = regexp.MustCompile(`(?i)([a-z]+:)?//[a-z0-9[][^\s"'()]*`)
	pageReference = regexp.MustCompile(`(?:href|src)="([^"]+)"|from "\./([^"]+)"`)
	chartTooltip  = regexp.MustCompile(`\btooltip\s*[:=.]\s*`)
	outboundLink  = regexp.MustCompile(`<a href="https://[^"]+">`)
)

func TestPageInsertsDataOnlyAsText(t *testing.T) {
	for name, content := range ownFiles(t, ".js") {
		if match := htmlInsertion.FindString(content); match != "" {
			t.Errorf("%s uses %s; container names and addresses come from the API, so build elements and set textContent instead", name, match)
		}
	}
}

func TestChartTooltipsInsertDataOnlyAsText(t *testing.T) {
	for name, content := range ownFiles(t, ".js") {
		for _, location := range chartTooltip.FindAllStringIndex(content, -1) {
			if !strings.HasPrefix(content[location[1]:], "textTooltip(") {
				t.Errorf("%s sets a chart tooltip with %q; ECharts inserts a tooltip formatter's string as HTML, so build tooltips with textTooltip from charts.js, which only takes elements", name, content[location[0]:min(location[1]+20, len(content))])
			}
		}
	}
}

func TestPageLoadsNothingFromOutsideTheServer(t *testing.T) {
	for name, content := range ownFiles(t, ".html", ".css", ".js", ".svg") {
		withoutSVGNamespace := strings.ReplaceAll(content, `xmlns="http://www.w3.org/2000/svg"`, "")
		if match := remoteURL.FindString(withoutOutboundLinks(name, withoutSVGNamespace)); match != "" {
			t.Errorf("%s refers to %s; the page must load everything from Wayout itself, and may only link to another site with a plain <a href=\"https://...\"> in its HTML", name, match)
		}
	}
}

func TestPageReferencesOnlyFilesItEmbeds(t *testing.T) {
	for name, content := range ownFiles(t, ".html", ".js") {
		for _, match := range pageReference.FindAllStringSubmatch(withoutOutboundLinks(name, content), -1) {
			reference := match[1] + match[2]
			if _, err := fs.Stat(Files(), path.Join(path.Dir(name), reference)); err != nil {
				t.Errorf("%s refers to %s, which isn't embedded: %v", name, reference, err)
			}
		}
	}
}

func withoutOutboundLinks(name, content string) string {
	if path.Ext(name) != ".html" {
		return content
	}
	return outboundLink.ReplaceAllString(content, "")
}

func ownFiles(t *testing.T, extensions ...string) map[string]string {
	t.Helper()
	contentsByName := map[string]string{}
	err := fs.WalkDir(Files(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && name == "vendor" {
			return fs.SkipDir
		}
		for _, extension := range extensions {
			if !entry.IsDir() && path.Ext(name) == extension {
				content, err := fs.ReadFile(Files(), name)
				if err != nil {
					return err
				}
				contentsByName[name] = string(content)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(contentsByName) == 0 {
		t.Fatalf("no embedded files with %v", extensions)
	}
	return contentsByName
}
