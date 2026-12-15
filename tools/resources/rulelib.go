package resources

// 4z: a control plane that keeps a rule library hands its directory to the
// node, and the node reads it when it starts. The embedded resources are the
// snapshot the binary was built from; the library carries everything synced
// since, so it is read the same way and wins over the embedded set.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	fingerslib "github.com/chainreactors/fingers/fingers"
	"github.com/chainreactors/neutron/templates"
	"gopkg.in/yaml.v3"
)

// The two rule library directories, named like the kinds the control plane syncs.
const (
	ruleDirFingers = "fingers"
	ruleDirPOCs    = "pocs"
)

// RuleDirReport is what loadRuleDir made of a rule library.
type RuleDirReport struct {
	Fingers int
	POCs    int
	// Rejected lists, as "path: reason", the files that did not parse. They are
	// left out; every other file is applied.
	Rejected []string
}

// IsZero says the library contributed nothing, not even a rejected file.
func (r RuleDirReport) IsZero() bool {
	return r.Fingers == 0 && r.POCs == 0 && len(r.Rejected) == 0
}

// loadRuleDir reads fingerprints under fingers/<category>/*.yaml and POC
// templates under pocs/*.yaml — the layout the embedded resources are
// generated from, so a rule reads the same in both places. A missing directory
// or kind is an empty library, not an error. One file that does not parse is
// rejected on its own: a bad rule must not keep the node from starting.
func loadRuleDir(dir string) (fingerslib.Fingers, []*templates.Template, RuleDirReport) {
	var report RuleDirReport
	if dir == "" {
		return nil, nil, report
	}
	fingerFiles := ruleFiles(filepath.Join(dir, ruleDirFingers))
	pocFiles := ruleFiles(filepath.Join(dir, ruleDirPOCs))
	if len(fingerFiles) == 0 && len(pocFiles) == 0 {
		return nil, nil, report
	}

	var fingers fingerslib.Fingers
	if items := ruleFingerItems(fingerFiles, &report); len(items) > 0 {
		content, err := json.Marshal(items)
		if err == nil {
			// The loader takes the whole list, so a finger it refuses is
			// reported against the directory, not against one file.
			fingers, err = fingerslib.LoadFingers(content)
		}
		if err != nil {
			report.Rejected = append(report.Rejected, fmt.Sprintf("%s: %v", filepath.Join(dir, ruleDirFingers), err))
			fingers = nil
		}
	}
	report.Fingers = len(fingers)

	var pocs []*templates.Template
	for _, file := range pocFiles {
		raw, err := os.ReadFile(file)
		if err != nil {
			report.Rejected = append(report.Rejected, fmt.Sprintf("%s: %v", file, err))
			continue
		}
		pocs = append(pocs, rulePOCs(file, raw, &report)...)
	}
	report.POCs = len(pocs)
	return fingers, pocs, report
}

// ruleFingerItems reads the finger files into the JSON list the embedded
// fingers are stored as, with the defaults the generator applies: a finger
// without a protocol is HTTP unless its file is under a socket directory, and
// its category is its file's parent directory.
func ruleFingerItems(files []string, report *RuleDirReport) []map[string]interface{} {
	var items []map[string]interface{}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			report.Rejected = append(report.Rejected, fmt.Sprintf("%s: %v", file, err))
			continue
		}
		var list []map[string]interface{}
		if err := yaml.Unmarshal(raw, &list); err != nil {
			report.Rejected = append(report.Rejected, fmt.Sprintf("%s: %v", file, err))
			continue
		}
		protocol := fingerslib.HTTPProtocol
		if strings.Contains(filepath.ToSlash(filepath.Dir(file)), "/socket") {
			protocol = fingerslib.TCPProtocol
		}
		category := filepath.Base(filepath.Dir(file))
		for _, finger := range list {
			if p, ok := finger["protocol"].(string); !ok || p == "" {
				finger["protocol"] = protocol
			}
			finger["link"] = ""
			finger["tag"] = []string{category}
			items = append(items, finger)
		}
	}
	return items
}

// revisionFile is the control plane's mark inside a rule library: the
// revision its content is at, written last, after the rules themselves.
const revisionFile = ".revision"

// RuleRevision reads the revision a rule library says it is at. A library
// without the mark answers ErrNoRevision: it was not filled by a control
// plane, so no revision can be asked of it. 4z
func RuleRevision(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, revisionFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %s", ErrNoRevision, dir)
	}
	if err != nil {
		return "", err
	}
	rev := strings.TrimSpace(string(data))
	if rev == "" {
		return "", fmt.Errorf("%w: %s", ErrNoRevision, dir)
	}
	return rev, nil
}

// ErrNoRevision is a rule library without a revision mark.
var ErrNoRevision = errors.New("rule library carries no revision")

// ruleFiles lists the YAML files under dir, in a stable order; a missing dir is
// an empty list.
func ruleFiles(dir string) []string {
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	var files []string
	walkErr := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".yaml", ".yml":
			files = append(files, path)
		}
		return nil
	})
	if walkErr != nil {
		// A directory that cannot be read contributes nothing; the startup
		// line reports the library as it stands.
		return nil
	}
	sort.Strings(files)
	return files
}

// rulePOCs parses one POC file: a single template, or a list of them.
func rulePOCs(file string, raw []byte, report *RuleDirReport) []*templates.Template {
	var doc interface{}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		report.Rejected = append(report.Rejected, fmt.Sprintf("%s: %v", file, err))
		return nil
	}
	var docs []interface{}
	switch value := doc.(type) {
	case nil:
		return nil
	case []interface{}:
		docs = value
	default:
		docs = []interface{}{value}
	}
	var out []*templates.Template
	for _, item := range docs {
		encoded, err := yaml.Marshal(item)
		if err != nil {
			report.Rejected = append(report.Rejected, fmt.Sprintf("%s: %v", file, err))
			return nil
		}
		var template *templates.Template
		if err := yaml.Unmarshal(encoded, &template); err != nil || template == nil {
			report.Rejected = append(report.Rejected, fmt.Sprintf("%s: %v", file, err))
			return nil
		}
		out = append(out, template)
	}
	return out
}
