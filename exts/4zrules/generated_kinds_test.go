package rules

import (
	"context"
	"strings"
	"testing"

	gogopkg "github.com/chainreactors/gogo/v2/pkg"
	sdkproton "github.com/chainreactors/sdk/proton"
	spraypkg "github.com/chainreactors/spray/pkg"
)

// Every new kind is exercised through the executioner path: `rules put`
// writes <kind>/gen/, the next real command sees it, a rewrite wins, `rm`
// removes it, and a second put works again. The operator-file variants live
// in the other tests; this is the generated area the command owns.
func TestGeneratedKindsReachTheNextRealCommand(t *testing.T) {
	dir := t.TempDir()
	brick, set := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	ctx := context.Background()
	put := func(kind, name, content string) {
		t.Helper()
		verdict, err := brick.Put(ctx, kind, name, []byte(content), nil)
		if err != nil || verdict.State != stateApplied {
			t.Fatalf("put %s/%s = %+v, %v; want applied", kind, name, verdict, err)
		}
	}
	remove := func(kind, name string) {
		t.Helper()
		verdict, err := brick.Remove(ctx, kind, name)
		if err != nil || verdict.State != stateApplied {
			t.Fatalf("rm %s/%s = %+v, %v; want applied", kind, name, verdict, err)
		}
	}

	t.Run("spray-rules", func(t *testing.T) {
		t.Cleanup(func() { spraypkg.SetInstanceRules(nil) })
		server, seen := dictServer(t)
		rule := func(text string) {
			put(kindSprayRules, "gen-rule", text)
			seen.reset()
			if _, err := runSprayFamily(t, set, server.URL, "--append-rule", "gen-rule"); err != nil {
				t.Fatalf("spray --append-rule: %v", err)
			}
		}
		rule("$h\n")
		if !seen.seen("/.h") {
			t.Fatalf("the generated rule did not run; paths=%v", seen.snapshot())
		}
		rule("$h $x\n")
		if !seen.seen("/.hx") {
			t.Fatalf("the rewritten generated rule did not run; paths=%v", seen.snapshot())
		}
		remove(kindSprayRules, "gen-rule")
		seen.reset()
		if _, err := runSprayFamily(t, set, server.URL, "--append-rule", "gen-rule"); err == nil {
			t.Fatal("the removed generated rule still resolved")
		}
		rule("$h $x $y\n")
		if !seen.seen("/.hxy") {
			t.Fatalf("the second generated rule did not run; paths=%v", seen.snapshot())
		}
	})

	t.Run("spray-common", func(t *testing.T) {
		t.Cleanup(func() { spraypkg.SetInstanceCommon(nil) })
		server, seen := dictServer(t)
		keyword := func(value string) {
			put(kindSprayCommon, "gen-common", "genkw:\n  - "+value+"\n")
			seen.reset()
			if _, err := runSprayFamily(t, set, server.URL, "-w", "{?@genkw#1}"); err != nil {
				t.Fatalf("spray -w: %v", err)
			}
		}
		keyword("gen-one")
		if !seen.seen("/gen-one") {
			t.Fatalf("the generated keyword did not run; paths=%v", seen.snapshot())
		}
		keyword("gen-two")
		if !seen.seen("/gen-two") {
			t.Fatalf("the rewritten generated keyword did not run; paths=%v", seen.snapshot())
		}
		remove(kindSprayCommon, "gen-common")
		seen.reset()
		_, _ = runSprayFamily(t, set, server.URL, "-w", "{?@genkw#1}")
		if seen.seen("/gen-one") || seen.seen("/gen-two") {
			t.Fatalf("the removed generated keyword still produced requests; paths=%v", seen.snapshot())
		}
		keyword("gen-three")
		if !seen.seen("/gen-three") {
			t.Fatalf("the second generated keyword did not run; paths=%v", seen.snapshot())
		}
	})

	t.Run("extract", func(t *testing.T) {
		t.Cleanup(func() {
			spraypkg.SetInstanceExtracts(nil)
			gogopkg.SetInstanceExtracts(nil)
		})
		server := extractServer(t)
		extract := func(pattern, want string) {
			put(kindExtract, "gen-extract", "- name: gen-extract\n  regexps:\n    - "+pattern+"\n")
			lines, err := runSprayFamily(t, set, server.URL, "--extract", "gen-extract")
			if err != nil {
				t.Fatalf("spray --extract: %v", err)
			}
			if !outputHas(lines, want) {
				t.Fatalf("the generated extract %q did not run; output=%q", want, lines)
			}
		}
		extract(`brick-a-[0-9]{5}`, "brick-a-11111")
		extract(`brick-b-[0-9]{5}`, "brick-b-22222")
		remove(kindExtract, "gen-extract")
		lines, err := runSprayFamily(t, set, server.URL, "--extract", "gen-extract")
		if err != nil {
			t.Fatalf("spray --extract after rm: %v", err)
		}
		if outputHas(lines, "brick-a-11111") || outputHas(lines, "brick-b-22222") {
			t.Fatalf("the removed extract still ran; output=%q", lines)
		}
		extract(`brick-c-[0-9]{5}`, "brick-c-33333")
	})

	t.Run("proton-keys", func(t *testing.T) {
		t.Cleanup(func() {
			sdkproton.SetInstanceTemplates(sdkproton.CategoryKeys, nil)
			spraypkg.SetInstanceProtons(spraypkg.ProtonKindFoundKeys, nil)
		})
		work := t.TempDir()
		put(kindProtonKeys, "gen-key", protonDoc("gen-key", "gen-key-a"))
		file := write(t, work, "keys.txt", "gen-key-a\n")
		if out := runProton(t, work, "-i", file, "-c", "keys", "--id", "gen-key"); !strings.Contains(out, "gen-key-a") {
			t.Fatalf("proton -c keys did not run the generated template:\n%s", out)
		}
		// The second consumer sees it too.
		server := bodyServer(t, "<html><body>gen-key-a</body></html>")
		lines, err := runSprayFamily(t, set, server.URL, "--keys")
		if err != nil {
			t.Fatalf("spray --keys: %v", err)
		}
		if !outputHas(lines, "gen-key-a") {
			t.Fatalf("spray --keys did not run the generated found_keys template; output=%q", lines)
		}
		// Rewrite, remove, second change.
		put(kindProtonKeys, "gen-key", protonDoc("gen-key-2", "gen-key-b"))
		if _, ok := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["gen-key"]; ok {
			t.Fatal("the rewritten generated template kept the old id")
		}
		remove(kindProtonKeys, "gen-key")
		if _, ok := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["gen-key-2"]; ok {
			t.Fatal("the removed generated template stayed in the layer")
		}
		put(kindProtonKeys, "gen-key", protonDoc("gen-key-3", "gen-key-c"))
		if got := sdkproton.InstanceTemplates(sdkproton.CategoryKeys)["gen-key-3"]; got == nil {
			t.Fatal("the second generated template did not reach the layer")
		}
	})

	t.Run("proton-spray", func(t *testing.T) {
		t.Cleanup(func() { sdkproton.SetInstanceTemplates(sdkproton.CategorySpray, nil) })
		work := t.TempDir()
		put(kindProtonSpray, "gen-spray", protonDoc("gen-spray", "gen-spray-a"))
		file := write(t, work, "spray.txt", "gen-spray-a\n")
		if out := runProton(t, work, "-i", file, "-c", "spray", "--id", "gen-spray"); !strings.Contains(out, "gen-spray-a") {
			t.Fatalf("proton -c spray did not run the generated template:\n%s", out)
		}
		put(kindProtonSpray, "gen-spray", protonDoc("gen-spray-2", "gen-spray-b"))
		remove(kindProtonSpray, "gen-spray")
		if _, ok := sdkproton.InstanceTemplates(sdkproton.CategorySpray)["gen-spray-2"]; ok {
			t.Fatal("the removed generated spray template stayed in the layer")
		}
		put(kindProtonSpray, "gen-spray", protonDoc("gen-spray-3", "gen-spray-c"))
		if got := sdkproton.InstanceTemplates(sdkproton.CategorySpray)["gen-spray-3"]; got == nil {
			t.Fatal("the second generated spray template did not reach the layer")
		}
	})

	t.Run("proton-spray-proton", func(t *testing.T) {
		t.Cleanup(func() { spraypkg.SetInstanceProtons(spraypkg.ProtonKindSprayProton, nil) })
		put(kindProtonSprayProton, "gen-sp", protonDoc("gen-sp", "gen-sp-a"))
		server := bodyServer(t, "<html><body>gen-sp-a</body></html>")
		lines, err := runSprayFamily(t, set, server.URL, "--keys")
		if err != nil {
			t.Fatalf("spray --keys: %v", err)
		}
		if !outputHas(lines, "gen-sp-a") {
			t.Fatalf("spray --keys did not run the generated spray_proton template; output=%q", lines)
		}
		put(kindProtonSprayProton, "gen-sp", protonDoc("gen-sp-2", "gen-sp-b"))
		server = bodyServer(t, "<html><body>gen-sp-b</body></html>")
		lines, err = runSprayFamily(t, set, server.URL, "--keys")
		if err != nil {
			t.Fatalf("spray --keys after rewrite: %v", err)
		}
		if outputHas(lines, "gen-sp-a") || !outputHas(lines, "gen-sp-b") {
			t.Fatalf("the rewritten spray_proton template did not win; output=%q", lines)
		}
		remove(kindProtonSprayProton, "gen-sp")
		lines, err = runSprayFamily(t, set, server.URL, "--keys")
		if err != nil {
			t.Fatalf("spray --keys after rm: %v", err)
		}
		if outputHas(lines, "gen-sp-a") || outputHas(lines, "gen-sp-b") {
			t.Fatalf("the removed spray_proton template still ran; output=%q", lines)
		}
		put(kindProtonSprayProton, "gen-sp", protonDoc("gen-sp-3", "gen-sp-c"))
		server = bodyServer(t, "<html><body>gen-sp-c</body></html>")
		lines, err = runSprayFamily(t, set, server.URL, "--keys")
		if err != nil {
			t.Fatalf("spray --keys after the second change: %v", err)
		}
		if !outputHas(lines, "gen-sp-c") {
			t.Fatalf("the second spray_proton template did not run; output=%q", lines)
		}
	})

	t.Run("proton-filters", func(t *testing.T) {
		t.Cleanup(func() {
			sdkproton.SetInstanceTemplates(sdkproton.CategoryKeys, nil)
			sdkproton.SetInstanceFilterExts(nil)
			sdkproton.SetInstanceFilterDirs(nil)
		})
		put(kindProtonKeys, "filter-key", filterTemplate("filter-key"))
		work := t.TempDir()
		write(t, work, "secret.conf", "gen-filter-x\n")
		write(t, work, "secret.txt", "gen-filter-z\n")
		scan := func() string {
			return runProton(t, work, "-i", work, "-c", "keys", "--id", "filter-key")
		}
		if out := scan(); !strings.Contains(out, "gen-filter-x") || !strings.Contains(out, "gen-filter-z") {
			t.Fatalf("the .conf/.txt files were not scanned before the filter:\n%s", out)
		}
		put(kindProtonFilters, "gen-filters", "always:\n  - .conf\n")
		if out := scan(); strings.Contains(out, "gen-filter-x") || !strings.Contains(out, "gen-filter-z") {
			t.Fatalf("the generated extension filter did not skip .conf:\n%s", out)
		}
		put(kindProtonFilters, "gen-filters", "always:\n  - .log\n")
		if out := scan(); !strings.Contains(out, "gen-filter-x") {
			t.Fatalf("the rewritten filter did not stop skipping .conf:\n%s", out)
		}
		remove(kindProtonFilters, "gen-filters")
		if out := scan(); !strings.Contains(out, "gen-filter-x") || !strings.Contains(out, "gen-filter-z") {
			t.Fatalf("the removed filter did not restore the scan:\n%s", out)
		}
		put(kindProtonFilters, "gen-filters", "always:\n  - .txt\n")
		if out := scan(); strings.Contains(out, "gen-filter-z") || !strings.Contains(out, "gen-filter-x") {
			t.Fatalf("the second generated filter did not skip .txt:\n%s", out)
		}
	})
}

// filterTemplate matches and extracts the two marker values the filter test
// writes.
func filterTemplate(id string) string {
	return "id: " + id + "\ninfo:\n  name: " + id + "\n  severity: info\n" +
		"file:\n  - extensions:\n      - all\n    matchers:\n      - type: regex\n        regex:\n          - gen-filter-[a-z]\n" +
		"    extractors:\n      - type: regex\n        regex:\n          - gen-filter-[a-z]\n"
}

// A generated rule with a built-in's identity covers it; rm puts the built-in
// back and the real command runs it again.
func TestGeneratedRuleCoversAndRestoresTheBuiltin(t *testing.T) {
	dir := t.TempDir()
	brick, set := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	t.Cleanup(func() { spraypkg.SetInstanceRules(nil) })
	server, seen := dictServer(t)
	if verdict, err := brick.Put(context.Background(), kindSprayRules, "filebak", []byte("$h\n"), nil); err != nil || verdict.State != stateApplied {
		t.Fatalf("put over the built-in = %+v, %v", verdict, err)
	}
	seen.reset()
	if _, err := runSprayFamily(t, set, server.URL, "--append-rule", "filebak"); err != nil {
		t.Fatalf("spray --append-rule: %v", err)
	}
	if !seen.seen("/.h") {
		t.Fatalf("the generated rule did not cover the built-in; paths=%v", seen.snapshot())
	}
	verdict, err := brick.Remove(context.Background(), kindSprayRules, "filebak")
	if err != nil || !verdict.RestoredBuiltin {
		t.Fatalf("rm = %+v, %v; want the built-in restored", verdict, err)
	}
	text, err := spraypkg.LoadRuleAndCombine([]string{"filebak"})
	if err != nil || strings.TrimSpace(text) == "" || strings.TrimSpace(text) == "$h" {
		t.Fatalf("the built-in rule did not come back after rm: %q, %v", text, err)
	}
}

// A filter value from the built-in resource is readable through
// `get --builtin`, the same way the other kinds' built-ins are.
func TestProtonFilterBuiltinTextIsReadable(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	text, err := brick.Get(kindProtonFilters, ".png", true)
	if err != nil || !strings.Contains(text, ".png") {
		t.Fatalf("get --builtin proton-filters .png = %q, %v", text, err)
	}
	text, err = brick.Get(kindProtonFilters, "node_modules", true)
	if err != nil || !strings.Contains(text, "node_modules") {
		t.Fatalf("get --builtin proton-filters node_modules = %q, %v", text, err)
	}
}

// spray-common lines count the values, matching the dictionary's line
// semantics; the state and the manifest agree.
func TestSprayCommonLinesCountValues(t *testing.T) {
	dir := t.TempDir()
	brick, _ := newBrickWithSet(t, dir, sprayFamilyEngines(t))
	t.Cleanup(func() { spraypkg.SetInstanceCommon(nil) })
	write(t, dir, "spray-common/multi.yaml", "kw:\n  - one\n  - two\n  - three\n")
	state := brick.Refresh(context.Background())
	record := file(t, state, "spray-common/multi.yaml")
	if record.State != stateApplied || record.Lines != 3 {
		t.Fatalf("spray-common record = %+v; want applied with three values", record)
	}
}
