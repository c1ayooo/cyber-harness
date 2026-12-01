package rules

import (
	"fmt"
	"sort"
	"strings"

	protonres "github.com/chainreactors/cyber/tools/proton/resources"
	gogopkg "github.com/chainreactors/gogo/v2/pkg"
	sdkproton "github.com/chainreactors/sdk/proton"
	spraypkg "github.com/chainreactors/spray/pkg"
	"github.com/chainreactors/utils/parsers"
	"gopkg.in/yaml.v3"
)

// The spray family and the proton family share the brick's apply path, but
// each kind calls a different typed instance layer. The proton templates are
// routed by their directory (keys / spray / spray-proton), never by a tag.
const (
	kindSprayRules        = "spray-rules"
	kindSprayCommon       = "spray-common"
	kindExtract           = "extract"
	kindProton            = "proton"
	kindProtonKeys        = "proton/keys"
	kindProtonSpray       = "proton/spray"
	kindProtonSprayProton = "proton/spray-proton"
	kindProtonFilters     = "proton-filters"

	protonCategoryKeys        = "keys"
	protonCategorySpray       = "spray"
	protonCategorySprayProton = "spray-proton"
)

// The two second consumers are function variables so a test can inject a
// failure and observe the rollback; production calls the library directly.
var (
	addGogoExtract = gogopkg.AddInstanceExtract
	addSprayProton = spraypkg.AddInstanceProton
)

// protonCategories is the explicit directory-to-resource routing the brick
// hands to the SDK; a proton file outside these directories is not a rule.
var protonCategories = map[string]string{
	protonCategoryKeys:        protonCategoryKeys,
	protonCategorySpray:       protonCategorySpray,
	protonCategorySprayProton: protonCategorySprayProton,
}

// parsedSprayRules is one .rule file: its name is the identity, the text is
// the words rule.
type parsedSprayRules struct {
	name string
	text string
}

// parsedSprayCommon is one YAML mapping of a mask keyword to its values.
type parsedSprayCommon struct {
	key    string
	values []string
}

// parsedExtract is one entry of an extract list. The same entry is handed to
// the spray layer as raw text and to gogo as a compiled extractor.
type parsedExtract struct {
	name      string
	extractor *parsers.Extractor
}

// parsedProton is one proton template with the directory that routed it.
type parsedProton struct {
	id       string
	category string
	doc      []byte
}

// parsedFilters is one filter file's contribution: extension names or
// directory names, depending on the file.
type parsedFilters struct {
	exts []string
	dirs []string
}

// sprayKindOf maps a path to the status kind the state file and the console
// use. The proton subdirectories collapse into one kind, "proton"; the
// routing category is read separately by protonCategoryOf.
func sprayKindOf(path string) string {
	switch {
	case strings.HasPrefix(path, kindSprayRules+"/"):
		return kindSprayRules
	case strings.HasPrefix(path, kindSprayCommon+"/"):
		return kindSprayCommon
	case strings.HasPrefix(path, kindExtract+"/"):
		return kindExtract
	case strings.HasPrefix(path, kindProton+"/"):
		if protonCategoryOf(path) != "" {
			return kindProton
		}
	case strings.HasPrefix(path, kindProtonFilters+"/"):
		return kindProtonFilters
	}
	return ""
}

// protonCategoryOf returns keys / spray / spray-proton for a proton path, or
// empty for anything that is not under one of those directories.
func protonCategoryOf(path string) string {
	rest := strings.TrimPrefix(path, kindProton+"/")
	if rest == path {
		return ""
	}
	category, _, ok := strings.Cut(rest, "/")
	if !ok {
		return ""
	}
	return protonCategories[category]
}

// parseSprayKind parses one file of the spray/proton family.
func parseSprayKind(kind, path string, data []byte) (parsed, error) {
	switch kind {
	case kindSprayRules:
		text := strings.TrimSpace(string(data))
		if text == "" {
			return parsed{}, fmt.Errorf("parse %s: the rule is empty", path)
		}
		name := strings.TrimSuffix(strings.TrimSpace(filepathBase(path)), ".rule")
		name = strings.TrimSuffix(name, ".RULE")
		if name == "" {
			return parsed{}, fmt.Errorf("parse %s: the rule has no file name", path)
		}
		return parsed{sprayRules: []parsedSprayRules{{name: name, text: string(data)}}}, nil
	case kindSprayCommon:
		var raw map[string]any
		if err := yaml.Unmarshal(data, &raw); err != nil {
			return parsed{}, fmt.Errorf("parse %s: %w", path, err)
		}
		if len(raw) == 0 {
			return parsed{}, fmt.Errorf("parse %s: the keyword file is empty", path)
		}
		var items []parsedSprayCommon
		for _, key := range sortedAnyKeys(raw) {
			values, err := stringList(raw[key])
			if err != nil {
				return parsed{}, fmt.Errorf("parse %s: keyword %q: %w", path, key, err)
			}
			if len(values) == 0 {
				return parsed{}, fmt.Errorf("parse %s: keyword %q has no values", path, key)
			}
			items = append(items, parsedSprayCommon{key: key, values: values})
		}
		return parsed{sprayCommon: items}, nil
	case kindExtract:
		var extracts []*parsers.Extractor
		if err := yaml.Unmarshal(data, &extracts); err != nil {
			return parsed{}, fmt.Errorf("parse %s: %w", path, err)
		}
		var items []parsedExtract
		for _, extract := range extracts {
			if extract == nil || strings.TrimSpace(extract.Name) == "" {
				return parsed{}, fmt.Errorf("parse %s: an extract has no name", path)
			}
			items = append(items, parsedExtract{name: strings.TrimSpace(extract.Name), extractor: extract})
		}
		if len(items) == 0 {
			return parsed{}, fmt.Errorf("parse %s: the extract list is empty", path)
		}
		return parsed{extracts: items}, nil
	case kindProton:
		category := protonCategoryOf(path)
		if category == "" {
			return parsed{}, fmt.Errorf("parse %s: proton files live under %s/keys, spray or spray-proton", path, kindProton)
		}
		var document yaml.Node
		if err := yaml.Unmarshal(data, &document); err != nil {
			return parsed{}, fmt.Errorf("parse %s: %w", path, err)
		}
		nodes := templateNodes(&document)
		if len(nodes) != 1 {
			return parsed{}, fmt.Errorf("parse %s: a proton file holds one template", path)
		}
		var doc struct {
			ID string `yaml:"id"`
		}
		if err := nodes[0].Decode(&doc); err != nil {
			return parsed{}, fmt.Errorf("parse %s: %w", path, err)
		}
		id := strings.TrimSpace(doc.ID)
		if id == "" {
			return parsed{}, fmt.Errorf("parse %s: the template has no id", path)
		}
		return parsed{protons: []parsedProton{{id: id, category: category, doc: data}}}, nil
	case kindProtonFilters:
		return parseFilterFile(path, data)
	}
	return parsed{}, fmt.Errorf("%s is not a rule file", path)
}

// parseFilterFile reads extensions.yaml's groups or directories.yaml's skip
// list. The content decides when the file name is not one of the two: a
// mapping with skip is a directory filter, anything else must be extension
// groups.
func parseFilterFile(path string, data []byte) (parsed, error) {
	base := strings.TrimSuffix(strings.TrimSuffix(filepathBase(path), ".yaml"), ".yml")
	var document struct {
		Always     []string `yaml:"always"`
		Executable []string `yaml:"executable"`
		Archive    []string `yaml:"archive"`
		Document   []string `yaml:"document"`
		Misc       []string `yaml:"misc"`
		Skip       []string `yaml:"skip"`
	}
	if err := yaml.Unmarshal(data, &document); err != nil {
		return parsed{}, fmt.Errorf("parse %s: %w", path, err)
	}
	dirs := base == "directories" || (base != "extensions" && len(document.Skip) > 0 && len(document.Always) == 0 && len(document.Executable) == 0)
	if dirs {
		values := cleanValues(document.Skip)
		if len(values) == 0 {
			return parsed{}, fmt.Errorf("parse %s: the skip list is empty", path)
		}
		return parsed{filterDirs: values}, nil
	}
	var values []string
	for _, group := range [][]string{document.Always, document.Executable, document.Archive, document.Document, document.Misc} {
		values = append(values, cleanValues(group)...)
	}
	values = dedupe(values)
	if len(values) == 0 {
		return parsed{}, fmt.Errorf("parse %s: no extension groups", path)
	}
	return parsed{filterExts: values}, nil
}

// putSprayKind hands one parsed file to the library instance layers. The
// record carries the file name for the file-identity kinds; the YAML kinds
// carry the keys/ids they contributed and take them out on removal.
func (e *Extension) putSprayKind(kind, path string, content []byte, read parsed, record *fileRecord) error {
	switch kind {
	case kindSprayRules:
		item := read.sprayRules[0]
		spraypkg.AddInstanceRule(item.name, item.text)
		record.names = []string{item.name}
		record.Lines = countLines(item.text)
	case kindSprayCommon:
		for _, item := range read.sprayCommon {
			spraypkg.AddInstanceCommon(item.key, item.values)
			record.names = append(record.names, item.key)
			record.Lines += len(item.values)
		}
	case kindExtract:
		// The spray layer owns the name/tag index for `spray --extract`; gogo
		// has its own object-level layer for the pre-command scans. A failure
		// on the second consumer puts the first one back, and drops the gogo
		// entries this file added before the failing one.
		names, err := spraypkg.AddInstanceExtract(content)
		if err != nil {
			return err
		}
		for _, item := range read.extracts {
			if err := addGogoExtract(item.extractor); err != nil {
				for _, name := range names {
					spraypkg.RemoveInstanceExtract(name)
				}
				for _, added := range read.extracts {
					gogopkg.RemoveInstanceExtract(added.name)
				}
				return fmt.Errorf("gogo extract %q: %w", item.name, err)
			}
		}
		record.names = names
		record.Lines = len(read.extracts)
	case kindProton:
		item := read.protons[0]
		var err error
		switch item.category {
		case protonCategoryKeys:
			// found_keys has two consumers: the proton `-c keys` command and
			// spray's `--keys`. The directory is the explicit route.
			if err = sdkproton.AddInstanceTemplate(protonCategoryKeys, item.id, item.doc); err == nil {
				if err = addSprayProton(spraypkg.ProtonKindFoundKeys, item.id, item.doc); err != nil {
					sdkproton.RemoveInstanceTemplate(protonCategoryKeys, item.id)
				}
			}
		case protonCategorySpray:
			err = sdkproton.AddInstanceTemplate(protonCategorySpray, item.id, item.doc)
		case protonCategorySprayProton:
			err = addSprayProton(spraypkg.ProtonKindSprayProton, item.id, item.doc)
		}
		if err != nil {
			return err
		}
		record.names = []string{item.id}
		record.Lines = 1
	case kindProtonFilters:
		for _, ext := range read.filterExts {
			sdkproton.AddInstanceFilterExt(ext)
			record.names = append(record.names, ext)
		}
		for _, dir := range read.filterDirs {
			sdkproton.AddInstanceFilterDir(dir)
			record.names = append(record.names, dir)
		}
		record.Lines = len(read.filterExts) + len(read.filterDirs)
	default:
		return fmt.Errorf("%s is not a spray-family rule", path)
	}
	return nil
}

// takeOutSprayKind removes one loaded file's contribution and lets each layer
// restore a same-name built-in.
func (e *Extension) takeOutSprayKind(kind string, record fileRecord) {
	switch kind {
	case kindSprayRules:
		spraypkg.RemoveInstanceRule(record.names[0])
	case kindSprayCommon:
		for _, key := range record.names {
			spraypkg.RemoveInstanceCommon(key)
		}
	case kindExtract:
		for _, name := range record.names {
			spraypkg.RemoveInstanceExtract(name)
			gogopkg.RemoveInstanceExtract(name)
		}
	case kindProton:
		category := protonCategoryOf(record.Path)
		for _, id := range record.names {
			switch category {
			case protonCategoryKeys:
				sdkproton.RemoveInstanceTemplate(protonCategoryKeys, id)
				spraypkg.RemoveInstanceProton(spraypkg.ProtonKindFoundKeys, id)
			case protonCategorySpray:
				sdkproton.RemoveInstanceTemplate(protonCategorySpray, id)
			case protonCategorySprayProton:
				spraypkg.RemoveInstanceProton(spraypkg.ProtonKindSprayProton, id)
			}
		}
	case kindProtonFilters:
		for _, name := range record.names {
			if isFilterExt(record, name) {
				sdkproton.RemoveInstanceFilterExt(name)
			} else {
				sdkproton.RemoveInstanceFilterDir(name)
			}
		}
	}
}

// isFilterExt decides which removal a recorded filter value takes. The record
// keeps extensions first and directories second, so a value present in
// filterExts is an extension.
func isFilterExt(record fileRecord, value string) bool {
	read, err := parseFilterFile(record.Path, []byte(record.source))
	if err != nil {
		return true
	}
	for _, ext := range read.filterExts {
		if ext == value {
			return true
		}
	}
	return false
}

// builtinKindID maps a Runtime kind to the directory the manifest is named
// after: the three proton categories report one "proton" kind, matching the
// shell's registry.
func builtinKindID(kind string) string {
	switch kind {
	case kindProtonKeys, kindProtonSpray, kindProtonSprayProton:
		return kindProton
	}
	return kind
}

// builtinItemsFor lists a kind's built-ins from the engine resources. An
// empty resource is no manifest, never an empty one.
func (e *Extension) builtinItemsFor(kind string) ([]builtinItem, error) {
	switch kind {
	case kindSprayRules:
		return sprayRuleItems(e.set.Resources.SprayConfig("spray_rule"))
	case kindSprayCommon:
		return sprayCommonItems(e.set.Resources.SprayConfig("spray_common"))
	case kindExtract:
		return extractItems(e.set.Resources.SprayConfig("extract"))
	case kindProton, kindProtonKeys, kindProtonSpray, kindProtonSprayProton:
		items, err := e.protonItems()
		if err != nil {
			return nil, err
		}
		category := protonCategoryOfKind(kind)
		if category == "" {
			return items, nil
		}
		var filtered []builtinItem
		for _, item := range items {
			if item.Category == category {
				filtered = append(filtered, item)
			}
		}
		return filtered, nil
	case kindProtonFilters:
		return filterItems()
	}
	return nil, nil
}

// protonCategoryOfKind maps a Runtime proton kind to its routing category.
func protonCategoryOfKind(kind string) string {
	switch kind {
	case kindProtonKeys:
		return protonCategoryKeys
	case kindProtonSpray:
		return protonCategorySpray
	case kindProtonSprayProton:
		return protonCategorySprayProton
	}
	return ""
}

// builtinItem is one entry of a names-and-counts manifest.
type builtinItem struct {
	Name     string `json:"name,omitempty"`
	ID       string `json:"id,omitempty"`
	Lines    int    `json:"lines"`
	Category string `json:"-"`
}

func sprayRuleItems(data []byte) ([]builtinItem, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var rules map[string]string
	if err := yaml.Unmarshal(data, &rules); err != nil {
		return nil, err
	}
	items := make([]builtinItem, 0, len(rules))
	for _, name := range sortedKeys(rules) {
		items = append(items, builtinItem{Name: name, ID: name, Lines: countLines(rules[name])})
	}
	return items, nil
}

func sprayCommonItems(data []byte) ([]builtinItem, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var common map[string]any
	if err := yaml.Unmarshal(data, &common); err != nil {
		return nil, err
	}
	items := make([]builtinItem, 0, len(common))
	for _, key := range sortedAnyKeys(common) {
		values, err := stringList(common[key])
		if err != nil {
			return nil, fmt.Errorf("keyword %q: %w", key, err)
		}
		items = append(items, builtinItem{Name: key, ID: key, Lines: len(values)})
	}
	return items, nil
}

func extractItems(data []byte) ([]builtinItem, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var extracts []*parsers.Extractor
	if err := yaml.Unmarshal(data, &extracts); err != nil {
		return nil, err
	}
	var items []builtinItem
	for _, extract := range extracts {
		if extract == nil || strings.TrimSpace(extract.Name) == "" {
			continue
		}
		items = append(items, builtinItem{Name: strings.TrimSpace(extract.Name), ID: strings.TrimSpace(extract.Name)})
	}
	return items, nil
}

// protonItems merges the three proton resources: found_keys and found_spray
// come from the proton resource package, spray_proton from the spray config.
func (e *Extension) protonItems() ([]builtinItem, error) {
	var items []builtinItem
	for _, source := range []struct {
		category string
		data     []byte
	}{
		{protonCategoryKeys, protonres.Config("found_keys")},
		{protonCategorySpray, protonres.Config("found_spray")},
		{protonCategorySprayProton, e.set.Resources.SprayConfig("spray_proton")},
	} {
		if len(source.data) == 0 {
			continue
		}
		var templates []map[string]any
		if err := yaml.Unmarshal(source.data, &templates); err != nil {
			return nil, fmt.Errorf("parse %s templates: %w", source.category, err)
		}
		for _, template := range templates {
			id, _ := template["id"].(string)
			if strings.TrimSpace(id) == "" {
				continue
			}
			items = append(items, builtinItem{Name: id, ID: id, Lines: 1, Category: source.category})
		}
	}
	return items, nil
}

func filterItems() ([]builtinItem, error) {
	var items []builtinItem
	for _, source := range []struct {
		data []byte
		ext  bool
	}{
		{protonres.Config("found_filter_ext"), true},
		{protonres.Config("found_filter_dir"), false},
	} {
		if len(source.data) == 0 {
			continue
		}
		fileName := "extensions.yaml"
		if !source.ext {
			fileName = "directories.yaml"
		}
		read, err := parseFilterFile(fileName, source.data)
		if err != nil {
			return nil, err
		}
		values := read.filterExts
		if !source.ext {
			values = read.filterDirs
		}
		for _, value := range values {
			items = append(items, builtinItem{Name: value, Lines: 0})
		}
	}
	return items, nil
}

// builtinText renders one built-in entry for `rules get --builtin`.
func (e *Extension) builtinText(kind, name string) (string, bool) {
	switch kind {
	case kindSprayRules:
		var rules map[string]string
		if len(e.set.Resources.SprayConfig("spray_rule")) == 0 || yaml.Unmarshal(e.set.Resources.SprayConfig("spray_rule"), &rules) != nil {
			return "", false
		}
		if text, ok := rules[name]; ok {
			return text, true
		}
	case kindSprayCommon:
		var common map[string]any
		if len(e.set.Resources.SprayConfig("spray_common")) == 0 || yaml.Unmarshal(e.set.Resources.SprayConfig("spray_common"), &common) != nil {
			return "", false
		}
		value, ok := common[name]
		if !ok {
			return "", false
		}
		values, err := stringList(value)
		if err != nil {
			return "", false
		}
		out, err := yaml.Marshal(map[string][]string{name: values})
		return string(out), err == nil
	case kindExtract:
		var extracts []*parsers.Extractor
		if len(e.set.Resources.SprayConfig("extract")) == 0 || yaml.Unmarshal(e.set.Resources.SprayConfig("extract"), &extracts) != nil {
			return "", false
		}
		for _, extract := range extracts {
			if extract != nil && strings.TrimSpace(extract.Name) == name {
				out, err := yaml.Marshal([]*parsers.Extractor{extract})
				return string(out), err == nil
			}
		}
	case kindProtonKeys, kindProtonSpray, kindProtonSprayProton:
		category := protonCategoryOfKind(kind)
		var data []byte
		switch category {
		case protonCategoryKeys:
			data = protonres.Config("found_keys")
		case protonCategorySpray:
			data = protonres.Config("found_spray")
		case protonCategorySprayProton:
			data = e.set.Resources.SprayConfig("spray_proton")
		}
		if len(data) == 0 {
			return "", false
		}
		var templates []map[string]any
		if yaml.Unmarshal(data, &templates) != nil {
			return "", false
		}
		for _, template := range templates {
			if id, _ := template["id"].(string); strings.TrimSpace(id) == name {
				out, err := yaml.Marshal(template)
				return string(out), err == nil
			}
		}
	case kindProtonFilters:
		return filterBuiltinText(name)
	}
	return "", false
}

// filterBuiltinText renders one built-in filter value from the proton
// resource, keeping the group it belongs to (always/executable/... or skip).
func filterBuiltinText(name string) (string, bool) {
	for _, data := range [][]byte{
		protonres.Config("found_filter_ext"),
		protonres.Config("found_filter_dir"),
	} {
		if len(data) == 0 {
			continue
		}
		var groups map[string][]string
		if yaml.Unmarshal(data, &groups) != nil {
			continue
		}
		for _, group := range sortedKeys(groups) {
			for _, value := range groups[group] {
				if value != name {
					continue
				}
				out, err := yaml.Marshal(map[string][]string{group: {value}})
				return string(out), err == nil
			}
		}
	}
	return "", false
}

// kindResourceEmpty says whether a kind's built-in resource is absent, which
// is what puts it in fallback_kinds.
func (e *Extension) kindResourceEmpty(kind string) bool {
	switch kind {
	case kindSprayRules:
		return len(e.set.Resources.SprayConfig("spray_rule")) == 0
	case kindSprayCommon:
		return len(e.set.Resources.SprayConfig("spray_common")) == 0
	case kindExtract:
		return len(e.set.Resources.SprayConfig("extract")) == 0
	case kindProton:
		return len(protonres.Config("found_keys")) == 0 && len(protonres.Config("found_spray")) == 0 && len(e.set.Resources.SprayConfig("spray_proton")) == 0
	case kindProtonFilters:
		return len(protonres.Config("found_filter_ext")) == 0 && len(protonres.Config("found_filter_dir")) == 0
	}
	return false
}

// namesOfParsed lists the identities one file contributes, for Get and for
// collision checks.
func namesOfParsed(kind string, read parsed) []string {
	switch kind {
	case kindSprayRules:
		if len(read.sprayRules) > 0 {
			return []string{read.sprayRules[0].name}
		}
	case kindSprayCommon:
		var names []string
		for _, item := range read.sprayCommon {
			names = append(names, item.key)
		}
		return names
	case kindExtract:
		var names []string
		for _, item := range read.extracts {
			names = append(names, item.name)
		}
		return names
	case kindProton:
		if len(read.protons) > 0 {
			return []string{read.protons[0].id}
		}
	case kindProtonFilters:
		return append(append([]string{}, read.filterExts...), read.filterDirs...)
	}
	return nil
}

func parsedCount(read parsed) int {
	return len(read.pocs) + len(read.fingers) + len(read.dicts) +
		len(read.sprayRules) + len(read.sprayCommon) + len(read.extracts) +
		len(read.protons) + len(read.filterExts) + len(read.filterDirs)
}

func filepathBase(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

func sortedAnyKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func stringList(value any) ([]string, error) {
	switch list := value.(type) {
	case []string:
		return list, nil
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			switch value := item.(type) {
			case string:
				out = append(out, value)
			case map[string]any, []any:
				return nil, fmt.Errorf("a value is not a scalar")
			default:
				out = append(out, fmt.Sprint(value))
			}
		}
		return out, nil
	case nil:
		return nil, nil
	case string:
		return []string{list}, nil
	}
	return nil, fmt.Errorf("a value is not a list")
}

func cleanValues(values []string) []string {
	var out []string
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return dedupe(out)
}

func dedupe(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
