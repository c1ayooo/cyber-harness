# 4zrcin fork of cyber-harness

4zrcin uses the Hub and scan node from the `tianwu/fixes` branch of
[c1ayooo/cyber-harness](https://github.com/c1ayooo/cyber-harness), the
maintained fork of
[chainreactors/cyber-harness](https://github.com/chainreactors/cyber-harness).
The fork's `master` has been fast-forwarded to the same content as upstream's.

## Remotes and branches

| Remote | Branch | Role |
|---|---|---|
| `upstream` | `master` | Upstream source |
| `origin` | `tianwu/fixes` | Maintained 4zrcin fork |

The local `master` tracks `upstream/master` without local patches. Its
checkout may lag the upstream commit already integrated into `tianwu/fixes`.
The maintained fork uses merge commits and fast-forward updates.

`4zdesign/NN` names an archived process document in [c1ayooo/4zdesign](https://github.com/c1ayooo/4zdesign), under `4zrcin/NN-….md`.

## Sync upstream

Fetch the two remotes separately. Compare the published fork with upstream
before creating a review worktree. `git cherry` can identify identical
patches. For refactored code, compare the affected behavior and its tests.

```sh
git fetch origin
git fetch upstream
git rev-list --left-right --count upstream/master...origin/tianwu/fixes
git cherry upstream/master origin/tianwu/fixes
git worktree add -b chore/harness-sync ../harness-sync origin/tianwu/fixes
git -C ../harness-sync merge upstream/master
```

For each merge conflict, check the upstream behavior and the contract the fork
test protects. If upstream supersedes a patch, keep the upstream implementation
and record the replacement in [Superseded patches](#superseded-patches).
During review, compare the worktree with both parents and run the tests for
the touched contracts. Run the affected package tests before updating
`tianwu/fixes`. Publish approved changes as a fast-forward of the remote fork
branch.

## Local patches

### Registered upstream files by exact path

`scripts/check-fork.sh` reads every backticked path from this heading up to
"## Superseded patches". The numbered entries describe each patch but often name a
directory or use a brace list the check cannot match, so this index lists every
modified upstream file by exact path. The budget is 20 added lines per upstream
Go source file that is not a test (4zdesign/19 red line 1); tests, docs and manifests
are registered without a budget (已决 24). Figures are added lines against
`upstream/master`, from the check itself.

- **#1 continued turn input to the inbox**
  - hooks: `agent/session/session.go` (20)
- **#2 resolved context_window with token usage**
  - hooks: `agent/loop.go` (8), `agent/retry.go` (20)
  - tests and docs: `agent/loop_test.go`, `agent/retry_test.go`
- **#3 per-session working directory** — includes the 2026-11-20 follow-up: the work dir is read on every turn, and curl creates a missing parent directory before writing
  - hooks: `agent/agent.go` (2), `agent/loop.go` (8), `agent/session/protocol.go` (4), `agent/session/session.go` (20), `agent/types.go` (11), `tools/curl/client.go` (13), `tools/curl/cookies.go` (8), `tools/files/fs.go` (8), `tools/files/list.go` (8), `tools/files/range.go` (8), `tools/playwright/browser.go` (9), `tools/playwright/interact.go` (2), `tools/playwright/recorder.go` (1), `tools/playwright/session.go` (5), `tools/playwright/storage.go` (2)
  - tests and docs: `tools/curl/client_test.go`, `tools/playwright/browser_test.go`
- **#4 activate a slow but working endpoint**
  - hooks: `agent/provider/state.go` (15)
  - tests and docs: `agent/provider/state_test.go`
- **#5 exclude agent tools via CYBER_EXCLUDE_TOOLS**
  - moved to `pkg/assembly` (4zdesign/19 P6): `cmd/cyber-scan/cli.go`
- **#6 native command invocation directories**
  - hooks: `tools/katana/katana.go` (7), `tools/neutron/neutron.go` (15), `tools/proton/command.go` (9), `tools/scan/command.go` (11), `tools/spray/spray.go` (7), `tools/toolargs/resolve.go` (15), `tools/zombie/zombie.go` (1)
  - tests and docs: `tools/neutron/neutron_test.go`, `tools/scan/command_test.go`
- **the rules command keeps dictionary names (2026-12-01, 4zrcin 37 #07b)** — `-d <name>` and `scan --dict <name>` are dictionary names (built-in or instance), not file paths; the per-turn path resolver turned every relative value into the workdir path, so the spray layer's `pkg.Dicts` lookup missed and it tried to open the name as a file. The tools now restore a value the spray registry knows after resolution. `tools/toolargs/preserve.go` (fork-owned) is the shared helper; `tools/spray/additions_dicts.go` and `tools/scan/additions_dicts.go` supply the predicate. End-to-end proof: `exts/4zrulescmd` and 4zrcin's `scripts/acceptance/rules-dicts.sh`.
  - hooks: `tools/scan/command.go` (its 1 line is part of the file's 11 cumulative), `tools/spray/spray.go` (its 1 line is part of the file's 8 cumulative)
  - fork-owned files: `tools/toolargs/preserve.go`, `tools/toolargs/preserve_test.go`, `tools/spray/additions_dicts.go`, `tools/scan/additions_dicts.go`
  - tests and docs: `tools/scan/command_test.go` (the instance-dictionary probe case)
  - tests: `go test ./tools/toolargs ./tools/spray ./tools/scan ./exts/4zrulescmd`; the full engine gate and `make check-fork STRICT=1`.
  - rollback: drop the two hook lines and the fork-owned files; `-d` is resolved as a path again.
- **#7 null device arguments and environment contracts** — includes the 2026-11-20 change that passes the per-turn tool environment through the invocation context instead of the process-level baseEnv
  - hooks: `core/operation/operation.go` (0), `tools/terminal/bash.go` (3)
  - tests and docs: `exts/scanner/testdata/prompt_main_system.golden`, `exts/scanner/testdata/prompt_scanner_system.golden`, `exts/skills/assets/runtime/arsenal.md`, `tools/terminal/bash_test.go`
- **#8 externally scheduled AOP mailboxes** — the native file contracts of the same 2026-11-06 change
  - hooks: `tools/files/tools.go` (2)
- **#9 fail fast on quota-exhausted 429**
  - hooks: `agent/provider/errors.go` (0), `agent/provider/types.go` (9), `agent/retry.go` (20)
  - tests and docs: `agent/provider/errors_test.go`, `agent/retry_test.go`
- **#10 OpenCode Go conversation routing**
  - hooks: `agent/agent.go` (2), `agent/provider/openai.go` (12), `agent/task.go` (1)
- **#11 scanner fixtures and Windows manifest alignment** — and the 2026-11-16 alignment with the rc10 hub/scan split
  - tests and docs: `exts/scanner/testdata/prompt_main_system.golden`, `exts/scanner/testdata/prompt_scanner_system.golden`
- **#12 session-stable system prompt**
  - hooks: `exts/prompt/defaults.go` (7)
  - tests and docs: `agent/session/prompt_test.go`
- **#14 isolate configuration-precedence tests**
  - tests and docs: `pkg/config/loader_test.go`
- **#52 isolate the remaining config tests**
  - tests and docs: `pkg/config/loader_test.go`, `cmd/agent/main_test.go`
- **#53 the scratch-directory tests hold on every platform**
  - tests and docs: `tools/curl/client_test.go`
- **#54 the OrderLab tests run where `python` is `python3`**
  - tests and docs: `cmd/harness/orderlab_test.go`
- **#55 the interop fixture test skips without the frontend package**
  - tests and docs: `aop/wire_test.go`
- **#56 the arsenal install suite skips when GitHub is not usable**
  - tests and docs: `tools/arsenal/arsenal_tool_test.go`
- **#15–#18 control-plane goal, recap off, external MCP, pluggable judges** — composition root
  - moved to `pkg/assembly` (4zdesign/19 P6): `cmd/cyber-scan/config.go`, `cmd/cyber-scan/profile.go`
  - tests and docs: `docs/configuration.md`, `docs/user/tools.md`
- **#17 external MCP servers**
  - moved to `pkg/assembly` (4zdesign/19 P6): `cmd/cyber-scan/extensions.go`, `cmd/cyber-scan/ioa_composition.go`
- **#20 both fork extension namespaces**
  - hooks: `agent/session/protocol.go` (4)
- **#22 the Hub becomes an embeddable library**
  - hooks: `cmd/cyber-harness/main.go` (5), `pkg/web/host/host.go` (14)
- **#23 the capture node fences, audits and ships evidence**
  - hooks: `tools/resources/resources.go` (8)
- **#24 the capture recipe: resources and engines compile out**
  - hooks: none left — the tag plumbing this patch added to the generated resources (and the fork-added resource twins) is deleted now that capture is a runtime flag of the one scan binary; the resources files are upstream-identical again
  - manifests: `cmd/audit/go.mod`, `cmd/audit/go.sum`, `go.mod`
- **#25 the capture recipe announces itself in the hello**
  - moved to `pkg/assembly` (4zdesign/19 P6): `cmd/cyber-scan/agent_transport.go`
- **#21–#37 scope rules, proxy seam, instance fence** — the proxy side of seam G2
  - hooks: `tools/proxy/config.go` (11), `tools/proxy/hub.go` (17), `tools/proxy/hub_traffic.go` (9), `tools/proxy/mitm.go` (15)
  - tests and docs: `tools/proxy/mitm_test.go`
- **E3 round (2026-11-27, 4zdesign/19 appendix E)** — seams G1 and G4, the evidence switch, the judge block, SubmitReview (G3), the verdict sidecar hook, the Policy slot in the base composition
  - hooks: `agent/session/dependencies.go` (3), `agent/session/protocol.go` (4), `agent/session/runtime.go` (17), `agent/session/session.go` (20), `exts/guardrail/runtime.go` (9), `exts/observe/extension.go` (3), `exts/proxy/extension.go` (20), `pkg/config/options.go` (12), `pkg/harness/base.go` (11)
  - tests and docs: `docs/configuration.md`, `exts/observe/extension_test.go`
  - the options.go figure includes the P6 capture-mode flag (12; was 11 through the E3 round)
- **fence section migration (已决 15/19/20)**
  - hooks: `pkg/config/resolved.go` (4), `pkg/config/sections.go` (14)
- **#38 evaluator usage accounting**
  - hooks: `agent/evaluator/evaluator.go` (20), `agent/evaluator/loop.go` (13), `agent/provider/anthropic.go` (3), `agent/provider/openai.go` (12)
  - tests and docs: `agent/evaluator/loop_test.go`
- **#39 aopws close frame**
  - hooks: `pkg/aopws/stream.go` (17)
  - tests and docs: `pkg/aopws/stream_test.go`
- **#40 ioa send refuses its own session**
  - hooks: `tools/ioa/commands.go` (19)
  - tests and docs: `exts/ioa/client/assets/cyber/okf/runtime/ioa-send.md`, `tools/ioa/commands_test.go`
- **#41 TLS version switch and POSIX drive paths**
  - hooks: `core/tool/run_command.go` (7), `tools/curl/client.go` (13), `tools/curl/curl.go` (2), `tools/curl/parse.go` (19), `tools/terminal/bash.go` (3)
  - tests and docs: `core/tool/run_command_test.go`, `tools/curl/client_test.go`
- **#42 lint and formatting**
  - hooks: `core/tool/run_command_windows.go` (2)
  - tests and docs: `aop/mux_lifecycle_test.go`, `exts/scanner/prompt_cyber_test.go`, `exts/scanner/skills/skills_test.go`
- **#43 the MCP alias bash-conflict rule is one function**
  - hooks: `exts/mcp/extension.go` (2)
- **#44 the session prompt speaks for the fork, not for a benchmark** — identity and authorization paragraphs realigned to operator-declared boundaries (4zdesign/26 D1–D4); the cyber skill no longer pre-decides which findings the operator sees (D5); goldens regenerate via the new -update-golden test flag
  - hooks: `exts/scanner/prompt_cyber.go` (4)
  - tests and docs: `exts/scanner/prompt_cyber_test.go`, `exts/scanner/skills/cyber/SKILL.md`, `exts/scanner/testdata/prompt_main_system.golden`, `exts/scanner/testdata/prompt_scanner_system.golden`
- **#45 the collaboration prompt states the send gate** — a SendDisabled option lets the prompt state that ioa send is refused instead of teaching a call the tool entry rejects; the fork assembly sets it (4zdesign/26 D6–D7). The disabled text lives in fork-added files in the same package; ioa read and the inbox guidance stay untouched
  - hooks: `exts/ioa/client/collaboration.go` (6)
  - tests and docs: `exts/ioa/client/prompt_send_disabled_test.go`
- **4zops connection registration tools** — `ops_register` / `ops_list` run on the
  participant API with the turn's own identity, so the control plane seals the
  credential and owns the `model` source. Assembly gates the pair behind the
  `ops` optional-tool group alongside `github`.
  - hooks: `pkg/assembly/extensions.go` (import + one optional group)
  - fork-owned files: `4zops/ops/uri.go`, `4zops/ops/tool/*`
  - tests: `cd ../4zops && go test -count=1 ./ops/...`; `go build ./pkg/assembly ./cmd/harness`
  - Rollback: drop the import, the `optionalToolEnabled(..., "ops")` block; nodes stop exposing the two tools.
- **fork notes**
  - tests and docs: `README.md`, `README_CN.md`
- **dependencies** — the chainreactors modules resolve to the c1ayooo forks; the audit module follows patch 24
  - manifests: `cmd/audit/go.mod`, `cmd/audit/go.sum`, `go.mod`, `go.sum`
- **build convergence (4zdesign/19 §7, P4)** — the engine/scan targets the shell forwards to, make resources, make check-fork
  - manifests: `Makefile`
- **the guardrail mode live switch reaches the 4z judge (2026-11-30, 4zrcin 28 号工单 07)** — upstream's UpdateConfig mode-only path flips only the guardrail runtime, which the 4z assembly keeps as the approval queue; the fence judge's mode was load-time-fixed and the Hub's shared codec refused the guardrail/fence sections outright, so a pushed mode never reached a node. Three pieces, all in fork-owned files or registered hooks: the shared codec declares the two sections (the node file's judge knobs follow the distributed document — the one documented exception to "product sections stay node-only"); the fence extension carries `SetMode`, the one hot admission knob (mode only; scope/prefixes/shadow stay load-time-fixed), which the scan profile's `SetGuardrailMode` flips alongside the runtime; the composition seeds the judge's mode from the guardrail section when the fence section names none, so a switched mode survives the next profile build. Upstream files touched:
  - hooks: `pkg/web/host/config_store.go` (4), `exts/guardrail/extension.go` (1)
  - fork-added files in upstream packages: `pkg/web/host/product_sections.go` (the section list; later grown to carry guardrail/fence/jev/passive-recon/mcp/search plus the tavily & duckduckgo gateway sections — the search ones with their `key` secrets), `exts/guardrail/section.go` (the declaration, shared with Declare)
  - tests and docs: `pkg/web/host/product_sections_test.go`, `exts/4zfence/judge_mode_test.go`, `pkg/assembly/fence_mode_test.go`
  - Tests: `go test ./pkg/web/host ./exts/4zfence ./pkg/assembly -count=1`; `make check-fork STRICT=1`
  - Rollback: drop the productSections hook, the SetMode path and the judgeMode seed; the pushed sections are refused again and the judge reverts to load-time mode.

`scripts/check-fork.sh` itself lives in a directory upstream ignores
(`.gitignore` has `/scripts/`), so it is tracked by force-add and updated with
`git add -u`. The negation the fork once added to `.gitignore` cannot re-include a
file whose directory is excluded; it is removed, and `.gitignore` is upstream again.


- **P6 scan assembly moved (2026-11-28)**
  - hooks: `cmd/cyber-scan/main.go`
  - tests and docs: `.github/workflows/ci.yml`, `.github/workflows/scanner-regression.yml`, `pkg/internal/architecture/architecture_test.go`
- **4ztemplates: the rules source is the fork's maintenance branch (2026-11-28)**
  - manifests: `.gitmodules`, `tools/templates`
  - generated data: `tools/proton/resources/data/found_filter_dir.bin`, `tools/proton/resources/data/found_keys.bin`, `tools/proton/resources/data/found_spray.bin` (written by `make resources`, 4zdesign/19 §5.3); the 2026-11-29 rules bump (1423d61f) regenerated `tools/resources/data/neutron.bin` and `tools/resources/data/http.bin` the same way
- **Rule hot reload borrows the live engine set (2026-11-28, 4zrcin docs/rules.md)** — and, since 2026-12-01 (4zrcin ticket 37-06), hands the live rule sets to the zombie engine
  - hooks: `exts/scanner/extension.go`, `tools/scan/engine/set.go` (15, the file's cumulative total; this hook is 6 of them)
  - the zombie engine rebuilds its fingerprint engine and `info.zombie`
    templates from the resource bytes on every call; the set.go hook installs
    the live sources from the running sdk engines right after the engine is
    built (the sources live in `exts/4zrules`'s libraries: zombie `pkg/live.go`
    and 4zgears `zombie/additions.go`, both fork-owned). Tests:
    `tools/scan/engine` `TestHotFingerIsUsedByTheNextZombieServiceCheck` and
    `TestHotZombieTemplateIsListedByTheNextZombieCall`, plus
    `exts/4zrules` `TestZombieCallsAreHeldFromStartToCompletion`. Rollback:
    delete the `InstallLiveSources` call; zombie is back on the bytes.
- **Extract presets are loaded when the engine set is built (2026-12-01, 4zrcin ticket 37-11b)**
  - hooks: `tools/scan/engine/set.go` (15, the file's cumulative total; this hook is 5 of them)
  - the sdk-gogo path never calls `pkg.LoadExtractor`, so `--extract <preset
    name>` compiled the name as a regexp. Right after the gogo engine is built
    the set calls the pure-addition `LoadExtractors` (4zgears
    `gogo/additions.go`) once; `-P extract` keeps reloading on demand, and a
    hot instance preset is merged in by the gogo fork's `LoadExtractor` hook.
    Tests: `tools/scan/engine`
    `TestBuiltinExtractPresetIsLoadedForTheNextGogoCall`,
    `TestHotExtractPresetIsUsedByTheNextGogoCall`,
    `TestExtractSelectionDoesNotOutliveTheCall`. Rollback: delete the
    `LoadExtractors` call; preset names are compiled as regexps again.
- **The zombie rule flags travel with the session work directory (2026-12-01, 4zrcin ticket 37-09)** — `--userrule`/`--pwdrule` are per-turn file arguments (a relative path is the session work directory's), while a preset rule name must survive that resolution
  - hooks: `tools/zombie/zombie.go` (13)
  - the two flags join `zombieFileFlags`, and `toolargs.PreserveFlagValues`
    (fork-owned `tools/toolargs/preserve.go`) restores a value the library
    knows as a rule name (`pkg.Rules`) after the per-turn path pass — the same
    shape as the `-d <dictionary name>` fix. Tests:
    `tools/toolargs/preserve_test.go`, `tools/zombie/rules_path_test.go`, and
    `tools/zombie/zombie_test.go` (the existing flag table gains the two
    flags).
    Rollback: delete the two map entries, the preserve call and the helper; a
    relative rule path is read from the process directory again.
- **fork rules appended to AGENTS.md (2026-11-28)**
  - tests and docs: `AGENTS.md`
  - the upstream 20 lines are untouched; a "4z fork" section is appended at
    the end so coding agents — which auto-read only the root AGENTS.md — see
    the fork's red lines where they actually read. Rollback: delete the
    appended section.
- **the Hub forwards node-directed traffic to the named node (4zrcin spec 24, node default egress proxy)**
  - hooks: `pkg/web/service/application_dispatch.go` (3), `pkg/web/service/agents_mux.go` (3)
  - the dispatch hook intercepts a `4zrcin.NodeRouting` sidecar payload before
    the namespace mux; the agent-mux hook completes the waiting forwarder with
    the node's native traffic reply. The logic lives in the fork-owned new
    files `pkg/web/service/traffic_forward.go` and
    `aop/payloads/noderouting.go` (the payload package stays stdlib+anypb, so
    the control plane imports the same shapes). Cause: the `traffic` namespace
    binds only inside the scan process, so control-plane routing requests need
    an explicit-node bridge across the Hub. Tests:
    `pkg/web/service/traffic_forward_test.go` (forward/reply/cancel/error
    shapes over the in-memory agent fake), `aop/payloads/payloads_test.go`
    (`TestNodeRouting`). Rollback: delete the hook lines and the two new
    files; the upstream messages are untouched.
- **#47 the subagent ops namespace (2026-11-30, 4zrcin ticket 29 #10)** — the
  operator console lists a run's live native subagents and terminates one.
  A new AOP namespace `cyber.z4subagentops` (fork-added
  `proto/types/4zsubagentops.proto` → `exts/4zsubagentops`, first
  fork-added .proto): the node side borrows the sessionexec tool's live
  registry (`exts/4zsubagentops`, installed in `pkg/assembly` next to
  `subagentext.NewTools()`), the hub side forwards per session like the
  guardrail namespace (`pkg/web/service/4zsubagentops.go`, fork-added file).
  The model-facing `subagent` tool stays the single owner of live state; the
  fork-added `agent/subagent/sessionexec/4zops.go` projects it with
  parent-session scoping and start times.
  - hooks: `agent/subagent/sessionexec/tool.go` (3), `agent/subagent/sessionexec/execution.go` (3), `cmd/gen/main.go` (1), `pkg/web/service/application_dispatch.go` (3), `pkg/web/service/agents_mux.go` (14); the last two files also carry the traffic forwarder's hooks (the entry above), so their totals are 6 and 17
  - tests and docs: `agent/subagent/sessionexec/4zops_test.go`, `agent/subagent/sessionexec/error_feedback_test.go` (the bare `Tool` literal gains the started map — the new field's zero value must not panic in `track`), `exts/4zsubagentops/extension_test.go`, `pkg/web/service/4zsubagentops_test.go`
  - the started map in `tool.go`/`execution.go` is the only upstream state
    change: two map writes so the console can show a start time. Tests:
    `go test ./agent/subagent/sessionexec ./exts/4zsubagentops ./pkg/web/service -run 'TestInstances|TestStopForSession|TestList|TestKill|TestUnknown|TestSubagentOps' -count=1`.
    Rollback: remove the assembly line, then the namespace registers nowhere
    and the console face reports the node unavailable.
- **#58 the skill store follows the skill directories (2026-12-02, 4zrcin 39
  #03)** — the skill library snapshots its directories once at graph load, so
  an uploaded skill needed a restart to reach the next turn. The fork-owned
  `exts/4zskillswatch` brick polls the library's own inputs (profile workdir's
  `.cyber/skills` / `.agent/skills` plus the CLI skill paths, reported by
  `Reloader.WatchRoots`), settles a 500 ms debounce over bursts, re-runs the
  library's scan and `Store.Replace`s the base set. The scan and the directory
  set stay owned by `exts/skills` (`exts/skills/reload.go`, fork-owned): the
  architecture test pins `agent/skills` installation — `NewStore`/`LoadFrom` —
  to that package, so the watcher borrows the `Reloader` handle the library
  publishes instead of calling `skills.LoadFrom` itself. Bundle contributions
  are resource handles and survive every replace; a failed scan keeps the
  previous contents and logs the diagnostics instead of silently emptying the
  list. Installed for every product assembly (capture recipes included) right
  after the base set. Spec: 4zdesign/39 §5.
  - hooks: `exts/skills/library.go` (3)
  - fork-owned files: `exts/skills/reload.go`,
    `exts/4zskillswatch/extension.go`, `exts/4zskillswatch/extension_test.go`,
    `pkg/assembly/extensions.go` (watcher registration)
  - tests: `go test ./exts/skills ./exts/4zskillswatch -count=1`;
    `make check-fork STRICT=1`
  - Rollback: remove the `Provide[Reloader]` hook in
    `exts/skills/library.go`, the watcher registration line in
    `pkg/assembly/extensions.go`, and delete the two fork-owned files; the
    skill store is a load-time snapshot again.
- **#59 Cyber Relay is composed at the product root** — upstream 011c2302 adds
  the Relay data-plane SDK, its gateway binding and skill. Its assembly lived
  in `cmd/cyber-scan/extensions.go`, which the fork already moved into
  `pkg/assembly`; the config and schema sides of that commit merge
  automatically, so without the assembly side `gateway.relay` would be
  accepted by the schema and then rejected at load as an unknown kind. The
  fork-owned assembly imports `relayext`, appends `relay.Gateway()` to the
  gateway bindings and loads the relay extension after gateway (gateway
  creates the client first). Upstream source files are taken unchanged; the
  protocol is untouched.
  - hooks: none in upstream files; moved assembly in `pkg/assembly/extensions.go`
  - tests and docs: `go test ./pkg/assembly ./exts/relay ./tools/relay ./pkg/internal/architecture -count=1`
  - Rollback: remove the import, the binding and the appended extension;
    `gateway.relay` then stays unavailable instead of half-configured.
- **the audit skills ride ordinary nodes (2026-11-30, 4zrcin ticket 34 #02)** —
  cyber-audit's three skill documents — workflow, tool usage, report contract —
  become built-in skills of every scan node, capture recipes included:
  discoverable in the skill list as `audit-workflow` / `audit-tools` /
  `audit-report`, readable by name through the skill store, and readable under
  `cyber://skills/audit/` through the read tool (the originals cross-reference
  each other with those absolute paths, so the prefix is not free to choose).
  The served documents are byte-identical copies of the nested audit module's
  originals in `cmd/audit/pkg/exts/audit/skills/`, pinned by a verbatim test
  that reads both sides from the same checkout — one changed byte turns it
  red, so the nested module stays the single source. The audit extension's own
  prompt contributions are deliberately NOT ported: its identity replacement
  would overwrite the scanner's identity section, and its same-id commands
  section would fail the scanner's `After` with "already exists", dropping the
  whole contribution. The two originals whose frontmatter is only
  `type: reference` (the third has none) cannot pass the skill parser's
  description requirement, so the extension supplies name/description as
  skill metadata in code instead of editing the documents; it contributes no
  prompt sections.
  - hooks: none — the logic lives in the fork-owned new package
    `exts/4zauditskills` plus one assembly line in `pkg/assembly/extensions.go`
  - tests and docs: `exts/4zauditskills/verbatim_test.go` (byte-identity pin),
    `exts/4zauditskills/extension_test.go` (discoverable + readable through a
    real base composition, prompt document unchanged with and without the
    extension), `pkg/assembly/audit_skills_test.go` (installed exactly once,
    full and capture recipes)
  - Tests: `go test ./exts/4zauditskills ./pkg/assembly ./pkg/internal/architecture -count=1`; `make check-fork STRICT=1`
  - Rollback: drop the `auditskillsext.New()` line in
    `pkg/assembly/extensions.go`; nodes return to a skill set without the
    audit documents.
- **the JEV takeover/learning switches flip while the node runs (2026-11-30,
  4zrcin ticket 34-08)** — `jev.mode` and `jev.learning` were load-time-fixed
  (five direct reads of `e.config.Learning`, two of `e.config.Mode`), the
  Hub's shared codec refused the `jev` section outright, and a takeover-off
  node assembled no jev extension at all, so no push could ever turn it on.
  Three pieces, shaped like the guardrail mode live switch: the shared codec
  declares the `jev` section (the node file's `jev` section follows the
  distributed document — the second documented exception to "product
  sections stay node-only"; `SharedRootKeys` picks the section up from the
  codec, no separate list); the node reload classifies a switch-only edit
  (`JEVSwitchChange`: only `mode`/`learning` differ, omitted fields keep the
  stored value) and reaches the profile's `SetJEVSwitch` instead of
  rebuilding, so a running run and its sessions stay; the extension carries
  `SetSwitch`/`Switch` on a mutex-guarded knob pair seeded from the section,
  every read goes through a snapshot (`knobsNow`), and the takeover-off
  assembly installs the extension (credentials required) so the switch has a
  path to act through — mode off gates both takeover and background learning
  exactly as the old absent extension did. A takeover that already crossed
  its boundary keeps its turn under the mode that admitted it; freezing
  learning stops queued work at its next gate, published Claims stay. The
  fence judge is untouched: it borrows the shared `jevapi.Client`, not the
  extension, and the extension's tool hooks stay inert without an active
  takeover.
  - hooks: `exts/jev/extension.go` (20), `exts/jev/trace.go` (3), `exts/jev/declare.go` (2), `exts/jev/compile.go` (1), `exts/jev/library_command.go` (2), `pkg/node/agent.go` (9)
  - fork-added files in upstream packages: `exts/jev/switch.go` (the knob pair, the snapshot reads and `SetSwitch`), `exts/jev/section.go` (the section accessor shared with Declare), `pkg/config/jev_switch.go` (the reload classification)
  - tests and docs: `docs/configuration.md`, `exts/jev/switch_test.go`, `pkg/config/jev_switch_test.go`, `pkg/web/host/jev_section_test.go`, `pkg/assembly/jev_switch_test.go`, `pkg/assembly/jev_profile_test.go` (the credential-without-takeover rows now expect the extension installed — the point of the change), `pkg/node/reload_jev_test.go`; `pkg/web/host/product_sections.go` gains the section (registered above with the guardrail mode switch)
  - Tests: `go test ./pkg/config ./pkg/web/host ./exts/jev ./pkg/assembly ./pkg/node -count=1`; `go test -race ./exts/jev -run TestRuntimeSwitch -count=1`; `make check-fork STRICT=1`
  - Rollback: drop the productSections entry, the `JEVSwitchChange`
    classification branch and `SetJEVSwitch`, and the extension's knob pair
    (restore the load-time `mode == "off"` early return); the jev section is
    refused again by the shared codec, switch-only pushes rebuild the
    profile, and the extension reverts to load-time-fixed switches.
- **the JEV projection budget is a deployment setting (2026-11-30, 4zrcin ticket 34-16)** —
  JEV judges one private evidence projection of the interaction: a synthetic
  system message carrying the deployment's system prompt plus the turn's
  messages. System and unnamed-user messages are constraints that are never
  evicted, and the budget was a fixed `32<<10`. A platform whose dispatch
  brief alone pushes the constraint floor past 32 KiB (4zrcin's: system prompt
  21,731 B + brief 12,209 B → 35,992 B projection) therefore had `beforeModel`
  return silently on every turn and the learning gate skip with the same
  reason — the takeover switch was wired to a gate that could never open.
  One knob, `jev.projection_bytes`, carries the budget through the existing
  `jev` section: the entry gate, the in-takeover re-projections, the
  evidence-cache bound and the learning gate read the same value, so a turn
  admitted under the budget is never re-projected under another. The default
  stays upstream's 32 KiB; the ceiling is the JEV provider's own 64 KiB
  request limit, refused at load instead of failing on every turn. The logic
  lives in the fork-owned new file `exts/jev/projection.go`; the section
  field, default and validation are hooks in `exts/jev/config.go`.
  - hooks: `exts/jev/config.go` (7), `exts/jev/execute.go` (4), `exts/jev/declare.go` (3), `exts/jev/library_command.go` (3)
  - fork-added files in upstream packages: `exts/jev/projection.go` (the budget constants and the one accessor)
  - tests and docs: `exts/jev/projection_test.go`, `docs/jev.md`, `docs/configuration.md`
  - Tests: `go test ./exts/jev -count=1`; `make check-fork STRICT=1`
  - Rollback: drop the field/default/validation, the accessor and the six
    call-site reads (restore the `32<<10` literals); the budget is fixed again
    and a task book at or above 32 KiB disengages JEV silently as before.
- **the control-plane exemption is endpoint-shaped (2026-11-30, 4zrcin 监工
  派发)** — patch 36's request exemption compared bare hostnames and, when the
  server URL was loopback, counted the whole loopback family as the platform
  (`127.0.0.0/8`, `localhost`, `::1`, any port). The request hook consulted it
  before judging and capturing, so with a loopback control plane every
  loopback endpoint's plaintext HTTP was forwarded unjudged and uncaptured —
  no scope-rule verdict, no traffic-verdict sidecar, nothing in the flow
  store — while the same address over HTTPS was judged at the CONNECT stage
  (tunnels never consult the exemption). A loopback HTTP target thereby
  bypassed the fence entirely. The exemption now covers exactly the platform's
  own endpoint, judged by endpoint (host:port): the server URL's host and
  effective port (explicit, or the scheme default 80/443), spelled as
  configured — no name-form equivalence (the 127/8 family match is deleted;
  a differently-spelled host is a target, and the executor's own bookkeeping
  calls carry the configured spelling, so exact equality is enough).
  Deliberately unchanged: the CONNECT stage does not consult the exemption, so
  a loopback authority is judged like any other, and a deny row naming the
  control plane still cannot take effect on the request path. The proxy hands
  the hook the request URL instead of the bare hostname; the policy lives
  where it lived — the proxy carries the generic hook, the fence decides.
  Boundary notes: the platform's other endpoints (the session proxy's own
  listener, the control plane's rem relay face, the IOA face when it sits on
  another port) are NOT exempt — an executor request to them is judged under
  the project rules and refused on a miss, which is the intended reading of
  "platform plumbing = the endpoints the node is configured to serve its own
  bookkeeping on" (the agent server URL). A legitimate loopback service a
  tool starts for itself is therefore judged like any target now and queues a
  pending asset on a miss under the allowlist fence — add a rule row or an
  instance allow-domain if the operator means to permit it.
  - hooks: `tools/proxy/mitm.go` (16 — the request hook hands over the
    request URL), `tools/proxy/hub.go` (17 — parameter spelling only),
    `exts/proxy/extension.go` (20 — the Config field's type spelling and
    comment; the file stays at its budget)
  - fork-owned files: `exts/4zfence/exemption.go` (the endpoint match:
    `endpointOf`; the 127/8 family check is deleted),
    `pkg/assembly/fence.go` (comment), fork-added `tools/proxy/scope_judge.go`
    (hook docs)
  - tests and docs: `exts/4zfence/scope_policy_internal_test.go` (the endpoint
    table replaces the loopback-family pin), `exts/4zfence/fence_enforcement_test.go`
    (`rtJudgeHubWith` carries the exemption the way the assembly wires it),
    `exts/4zfence/loopback_exemption_test.go` (new: judged+captured loopback
    plaintext, the platform endpoint staying exempt, the loopback CONNECT
    still judged), `tools/proxy/scope_judge_test.go` (the seam test's canned
    hook compares host:port)
  - Tests: `go test ./exts/4zfence ./tools/proxy ./exts/proxy ./exts/guardrail ./pkg/assembly ./exts/observe ./agent/session -count=1`; `make check-fork STRICT=1`
  - Rollback: restore the hostname comparison in `mitm.go` and the
    loopback-family match in `exemption.go`; the whole loopback family is
    exempt again and loopback plaintext HTTP returns past the fence.

- **the honeypot signature sidecar (2026-12-01, 4zrcin 派发)** — scan
  targets get a static honeypot assessment. The fork-owned `exts/4zhoney` brick
  embeds the 11-signature library (`exts/4zhoney/signatures.json`, each entry
  carries its public source) and matches the observed port, banner or HTTP
  Server header, HTTP title and body fragment; the highest matching confidence
  is the score. It attaches the JSON-in-Any sidecar `4zrcin.HoneypotVerdict`
  (new contract file `aop/payloads/honeypot.go`: target, tool, score, and per
  hit the signature id/name, confidence and the satisfied conditions with their
  observed values) to the scan artifact event or captured HTTP flow event that
  produced the observation. Old readers ignore unknown sidecars and the
  upstream messages are untouched. The decoration seam is the shared event
  stream: a one-slot `SetDecorator` hook runs the brick's decorator after
  stamping and before observers; the hook is one field, one setter and one
  call in `core/events/stream.go`, and all assessment logic — its panic
  isolation included — lives in `exts/4zhoney`. The brick is installed with
  one line in `pkg/assembly/extensions.go`; capture-only nodes keep it because their
  captured flows are the only observations they see. Inputs stop where the
  public contracts stop: a non-HTTP banner crosses the artifact boundary only
  as gogo's 13-byte response prefix (the full socket response stays in gogo's
  internal Result.Content), so long banner signatures stay quiet on artifacts;
  the HTTP Server header and the captured flow body are the reachable
  banner/body inputs. TLS certificate subject/issuer do not cross either
  boundary (gogo keeps DNS names only), so certificate signatures stay quiet —
  the gap is deliberate, not guessed.
  - hooks: `core/events/stream.go` (19)
  - tests and docs: `core/events/decorate_test.go`,
    `aop/payloads/honeypot_test.go`, `exts/4zhoney/detect_test.go`,
    `exts/4zhoney/extension_test.go`, `docs/scan.md`
  - Tests: `go test ./exts/4zhoney ./core/events ./pkg/assembly -count=1`;
    `(cd aop && go test ./payloads -count=1)`; `make check-fork STRICT=1`
  - Rollback: delete the `honeyext.New()` line (and its import) in
    `pkg/assembly/extensions.go`; the stream keeps an empty decorator list and
    behaves exactly as upstream, and nodes stop reporting honeypot verdicts.
- **node rule sync rides an explicit-node sidecar (2026-12-01, 4zrcin ticket 15)** —
  a remote full-engine node receives the control plane's instance rule library
  over a new `4zrcin.RulesSync` sidecar, shaped like `4zrcin.NodeRouting`: the
  envelope and the rules sync message carry no destination, so the control
  plane wraps both and the Hub unwraps before forwarding. The node side is the
  fork-owned extension `exts/4zrulesync` (new proto
  `proto/types/4zrulessync.proto`, generated into that package); it borrows the
  brick's `Sync` surface, writes the pushed snapshot atomically, prunes the
  files a full mirror no longer names (`.node/` excepted), and answers with the
  on-disk digest and the brick's state report. The payload helpers live in the
  fork-owned `aop/payloads/rulessync.go`; the Hub forwarder in the fork-owned
  `pkg/web/service/rulessync.go`.
  - hooks: `pkg/web/service/application_dispatch.go` (3), `pkg/web/service/agents_mux.go` (3), `cmd/gen/main.go` (1)
  - assembly: `pkg/assembly/engines_full.go` gains `rulessync.New()` (fork-owned file)
  - tests: `exts/4zrulesync/extension_test.go`, `pkg/web/service/rulessync_test.go`
  - Tests: `go test ./exts/4zrulesync ./pkg/web/service -run 'RulesSync|Push|Query|OldNode' -count=1`; `make check-fork STRICT=1`
  - Rollback: delete the two hook calls and the assembly line; old nodes answer
    `UNSUPPORTED_NAMESPACE` and the control plane records "node does not support
    rule sync", with the protocol files left unused.
- **the WAF outbound slowdown rides the session (2026-12-09, 4zrcin waf-slowdown)** — the second WAF phase: after the operator's 继续 resolves a WAF stop, the shell's dispatch attaches a `4zrcin.WafSlowdown` pacing payload (the project `waf_policy`'s `slowdown_ms`; nothing rides when it is unset) to the resumed turn, and the node serialises that session's outbound tool calls behind the minimum interval. All engine-side pieces are fork-owned files: the payload in `aop/payloads/wafslowdown.go` (JSON-in-Any, both namespaces), the pacing extension in the `4zcontrol` module's `extension/wafslowdown` (tool.before pacing on a `wafpolicy.Gate`, child-session inheritance, per-turn carried state — absence clears), and two composition lines in `pkg/assembly/profile.go`. No upstream Go file carries a hook; the protocol only gains a payload type URL.
  - assembly: `pkg/assembly/profile.go` (fork-owned) — `wafslowdownext.New()` in the session values and its `TurnDecorator` on `agentConfig.TurnDecorators`
  - manifests: `go.mod` (`require github.com/c1ayooo/4zcontrol` + `replace ../4zcontrol`)
  - tests: `aop/payloads/wafslowdown_test.go`; the extension's behavior tests live in the `4zcontrol` checkout (`extension/wafslowdown/wafslowdown_test.go`, fake clock)
  - Tests: `go test ./aop/payloads ./pkg/assembly -count=1`; `make check-fork STRICT=1`; in `4zcontrol`: `go test ./extension/wafslowdown ./wafpolicy`
  - Rollback: drop the two composition lines and the go.mod require; the payload type goes unrecognized and turns run unpaced, exactly as before.

### Upstream files moved into fork-owned packages

Whole upstream files relocated into a fork-owned package (4zdesign/19 P6). Their upstream
path is registered here so `scripts/check-fork.sh` can tell a deliberate move from an
accidental deletion; the content is upstream's plus the registered hooks, byte for
byte apart from the package clause. A merge with upstream follows the rename and lands
an upstream change on the new path.

`cmd/cyber-scan` → `pkg/assembly` (the scan command's assembly, 2026-11-28):

- hooks: `cmd/cyber-scan/agent_transport.go`, `cmd/cyber-scan/browser.go`, `cmd/cyber-scan/bundle.yaml`, `cmd/cyber-scan/bundle_external.go`, `cmd/cyber-scan/bundle_spec_generated.go`, `cmd/cyber-scan/cli.go`, `cmd/cyber-scan/config.go`, `cmd/cyber-scan/config_commands.go`, `cmd/cyber-scan/discovery.go`, `cmd/cyber-scan/extensions.go`, `cmd/cyber-scan/http_serve.go`, `cmd/cyber-scan/inbox.go`, `cmd/cyber-scan/ioa.go`, `cmd/cyber-scan/ioa_composition.go`, `cmd/cyber-scan/mode_profile.go`, `cmd/cyber-scan/modes.go`, `cmd/cyber-scan/pidlock.go`, `cmd/cyber-scan/pidlock_unix.go`, `cmd/cyber-scan/pidlock_windows.go`, `cmd/cyber-scan/profile.go`, `cmd/cyber-scan/record_absent.go`, `cmd/cyber-scan/record_linked.go`, `cmd/cyber-scan/scanner_catalog.go`, `cmd/cyber-scan/scanner_mode.go`, `cmd/cyber-scan/stdio.go`
- tests and docs: `cmd/cyber-scan/architecture_test.go`, `cmd/cyber-scan/bundle_test.go`, `cmd/cyber-scan/cli_fuzz_test.go`, `cmd/cyber-scan/cli_recon_test.go`, `cmd/cyber-scan/cli_test.go`, `cmd/cyber-scan/composition_test.go`, `cmd/cyber-scan/config_commands_test.go`, `cmd/cyber-scan/config_test.go`, `cmd/cyber-scan/gateway_test.go`, `cmd/cyber-scan/http_serve_test.go`, `cmd/cyber-scan/imports_record_test.go`, `cmd/cyber-scan/imports_test.go`, `cmd/cyber-scan/inbox_e2e_test.go`, `cmd/cyber-scan/inbox_test.go`, `cmd/cyber-scan/ioa_test.go`, `cmd/cyber-scan/jev_profile_flow_test.go`, `cmd/cyber-scan/jev_profile_test.go`, `cmd/cyber-scan/manifest_test.go`, `cmd/cyber-scan/modes_test.go`, `cmd/cyber-scan/pidlock_test.go`, `cmd/cyber-scan/profile_test.go`, `cmd/cyber-scan/provider_reload_test.go`, `cmd/cyber-scan/record_declaration_test.go`, `cmd/cyber-scan/scanner_available_test.go`, `cmd/cyber-scan/task_lifecycle_test.go`

1. **`fix(session): deliver continued turn input to the inbox`**
   `agent/session/session.go`.
   A `Continue` turn called `agent.Continue` without pushing its new user
   message into the mailbox. `validateContinue` then rejected the turn with
   `cannot continue from message role: assistant` whenever the previous turn
   ended on an assistant message (every steer after a cancelled run).

2. **`feat(usage): report the resolved context_window with token usage`**
   `agent/retry.go`, `agent/loop.go`, `agent/loop_test.go`.
   The model window is resolved inside the agent (`ModelContextWindow`) but a
   control plane only saw `context_tokens`, so 4zrcin duplicated the model table
   to place its 85% handoff line (D80) — wrong for any model whose real window
   differs from the profile fallback. `usage.detail.context_window` now carries
   the resolved window, and the transcript keeps it scalar instead of summing it
   with the additive detail counters.

3. **`feat(session): per-session working directory`**
   `agent/session/protocol.go`, `agent/session/session.go`, `agent/session/workdir_test.go`,
   `agent/types.go`, `agent/loop.go`, `agent/workdir_test.go`, `tools/files/*`,
   `tools/playwright/*`, `core/tool` (no change needed; tools already read
   `operation.WorkDirFromContext`).
   Upstream AOP has no session working directory: `OpenSessionRequest` has no
   work-dir field and one agent process serves every run, so tools resolve
   relative paths against the agent's process directory. 4zrcin sends a work-dir
   extension on `OpenSessionRequest` (`type.googleapis.com/tianwu.WorkDir`,
   JSON `{"work_dir":"<absolute path>"}`); the agent stores it per session
   (`SessionOptions.WorkDir` → `agent.Config.WorkDir`), puts it in each tool
   invocation's `operation.Invocation.WorkDir`, and the files/playwright tools
   resolve their relative input/output paths against it. The `os.Root` boundary
   stays the agent's configured directory: a workspace outside it is refused.
   Empty/absent extension keeps the old behavior, so old control planes and new
   agents stay compatible. Tests: `go test ./agent ./agent/session ./tools/files ./tools/playwright`.

4. **`fix(provider): activate a slow but working endpoint`**
   `agent/provider/state.go`, `agent/provider/state_test.go`.
   The probe that decides whether a configured endpoint becomes this node's
   provider used a hard-coded 5s timeout. A gateway whose first token takes
   3-7s is usable but failed that probe; the caller treated the reload as
   rejected, discarded the candidate, and kept the provider-disabled profile —
   every session then failed with `agent provider is nil`, and the control
   plane's readiness gate (agent present but no provider/model) never passed.
   Activation (`Reload`) now uses the full request probe budget
   (`llmProbeTimeout`, 30s); the fast 5s probe remains for live `Update`
   replacement, where failing keeps the previous client. The probe helper takes
   an explicit timeout so the two paths cannot drift apart again.
   Test: `go test ./agent/provider -run TestReloadKeepsAProviderWhoseEndpointIsSlowToAnswer`.

5. **`feat(aiscan): exclude agent tools via CYBER_EXCLUDE_TOOLS`**
   `cmd/aiscan/*`.
   The harness always installs the native `subagent` tool once a session
   configuration exists; `--tools` only selects search/browser/record and
   `--no-agent` removes the whole agent. A subagent child session is created
   outside 4zrcin's ledger (no run/usage/parent/cancel record), so 4zrcin starts
   every host with `CYBER_EXCLUDE_TOOLS=subagent` and keeps
   `--allow-native-subagent` as the explicit operator escape hatch. The
   variable is an exclusion list owned by the host process, not a prompt rule.
   Tests: `go test ./cmd/aiscan`.

6. **Native command invocation directories** (2026-11-06, 4zrcin D127)
   The control plane and shell already pass the per-session working directory
   into Execution.Dir. Scanner commands instead resolved file flags against
   their shared startup Base.WorkDir, so a shell-created case/raw directory
   existed while gogo wrote relative to the host root. Base.ResolvePaths now
   uses execution directory, then invocation context, then startup default;
   gogo, spray, zombie, neutron, proton, scan and katana use that boundary.
   Existing path normalizers in gogo/katana are removed in favor of the common
   resolver. No process-wide chdir or mutation of the shared command is used.
   Explicit native file arguments follow the command's shell directory,
   including after cd. This does not rewrite scanner-internal default config
   or scratch paths, and does not create missing output parent directories.
   A foreground proton with empty stdin reports missing input rather than
   a successful no-findings scan; explicit empty files remain valid input.
   Tests: actual gogo through shell and registry, loopback-only input/output,
   shell cd, resolution precedence and concurrent calls; existing command and
   terminal regressions. The gogo directory regression fails on the previous
   binding and passes on the new one. Rollback: restore the previous checkout
   and rebuild the executor; no user data migration is performed.

7. **Null device arguments and environment contracts** (2026-11-06, 4zrcin D129)
   Touch passed `/dev/null` to the built-in curl output flag on Windows.
   The embedded shell already maps null redirection correctly; curl instead
   joined that path to the case directory. Its file resolver now maps the
   POSIX null device to os.DevNull for body, header, trace and file inputs.
   Loopback HTTP regressions cover body/header/trace discard with write-out,
   and the terminal regression proves shell redirection needs no new handler.
   Native bash descriptions identify the host OS/architecture and POSIX
   interpreter; file schemas identify session-relative paths. Arsenal knowledge
   distinguishes host artifacts, the file-service root and WSL environments.
   No distribution name, forced installation or attack workflow is introduced.
   Tests: tools/curl, tools/terminal, tools/files, tools/arsenal, exts/skills.
   Rollback: restore the prior fork revision and rebuild the executor; no data
   migration or system configuration change is involved.

8. **Externally scheduled AOP mailboxes** (2026-11-06, 4zrcin D129)
   Idle native sessions can start automatic model turns on peer/background
   input. A control plane owns tracked turn admission and pause, so its
   existing workspace extension now forwards the runtime's SingleTask option.
   This is opt-in; standalone sessions retain native automatic behavior.
   SingleTask already disables mailbox-triggered scheduling, while explicit
   RunTurn continuation and active mailbox admission remain available. Preserve
   the policy through native clear/compact/resume session rotation as well.
   No tools are removed and no model, strategy or fee policy is introduced.
   Tests: AOP extension -> runtime -> idle delivery -> explicit execution,
   repeated manual turns, rotation, active delivery, and the existing native
   automatic-session tests. 4zrcin observes new directed commander messages
   and wakes its own paused-aware scheduler; historical replay never does.
   Rollback requires rebuilding both executables from matching revisions;
   there is no user-data migration.

9. **`fix(provider): fail fast on quota-exhausted 429`** (2026-11-11, 4zrcin D67/D95)
   `agent/provider/errors.go`, `agent/provider/types.go`, `agent/retry.go`,
   tests in `agent/retry_test.go` and `agent/provider/errors_test.go`.
   A gateway may report an exhausted account as HTTP 429 (WorkBuddy answers
   `{"error":{"type":"insufficient_quota",...}}` with `Retry-After: 60`). The
   retry loop treated every 429 as transient and retried for ~9 minutes, so the
   control plane saw only `status llm_request` events: runs neither failed nor
   paused, and credential rotation/fallback could not trigger. `APIError`
   `IsRetryable` now returns false for a 429 whose body carries quota/billing
   markers (OpenAI `insufficient_quota`, `insufficient balance`, Chinese
   `额度已用尽` / `余额不足`, …); a plain rate-limit 429 still retries, and
   plain/wrapped errors go through the same text check. The vendor body still
   reaches the control plane, which classifies it as quota and pauses or switches
   per D67/D95. Tests: quota 429 call count == 1 with the body preserved, plain
   429 still retryable, provider classification table.

10. **OpenCode Go conversation routing** (2026-11-12, 4zrcin D149)
    OpenCode Go uses `https://opencode.ai/inference/go/openai/v1` and expects
    a stable `x-opencode-session` plus the client's own User-Agent. The existing
    OpenAI adapter only set Authorization; 4zrcin's AOP request has no vendor
    HTTP-header injection contract, so this fix belongs at the provider boundary.
    The OpenAI adapter now binds headers per request for non-streaming, SSE,
    catalogue and auxiliary requests. The exact HTTPS opencode.ai hostname is
    checked; metered and subscription URL prefixes are preserved. Pasted full
    chat endpoints are normalized without duplicating the suffix.

    Logical model conversation identity survives physical session rotations;
    event SessionID and existing prompt_cache_key semantics are unchanged.
    Agent runs bind the logical identity into context for auxiliary model calls;
    independent child tasks reset it. Requests without an owning conversation
    use a provider-local auxiliary identity. Shared providers never mutate a
    global current-session header.

    Tests: `go test ./agent ./agent/session ./agent/provider`, `go vet ./agent/...`;
    targeted cases cover concurrent conversations, SSE, auxiliary context,
    hostname boundaries, cache-key preservation and compaction rotation.
    `CYBER_TEST_OPENCODE_KEY` explicitly opts into `TestOpenCodeLiveChatAndStream`;
    it is skipped by default and never saves the key. Actual Go non-streaming
    and streaming requests passed during 4zrcin's review.
    Rollback: retain the previous executable and rebuild without this patch;
    no schema, stored credentials or project data are migrated. The same
    OpenCode patch was validated on `codex/opencode-session` and this rebased
    `codex/upstream-sync-20261112` worktree. Publication consolidates the #200
    base and test-fixture corrections into the sole maintained patch branch,
    `tianwu/fixes`, using the checked remote-tip lease described above.

11. **Scanner test resource and Windows manifest alignment** (2026-11-12)
    Test-only changes in `tools/scan/main_test.go`,
    `tools/scan/engine/main_test.go`, `tools/scan/command_test.go` and
    `cmd/aiscan/manifest_test.go`. Both scan test binaries initialize resources
    through the host's existing `InitWithOptions` and close the engines after
    the suite. Worker counts and local dictionary/crawl/Host assertions stay
    intact; JS/URL extraction rules must be installed before crawling. The
    manifest assertion accepts the complete Windows tag set without only
    `netgo`, preserving the native DNS build policy and exact matching for
    every other tag. Missing sqlite and unexpected tags are still rejected.
    Tests pass for default, production full, and netgo full scan compositions,
    shuffled/repeated scan execution, the complete production full aiscan
    suite and focused manifest checks. No scanner/dependency runtime behavior
    is changed; missing crawl resources still need validation in the dependency.

12. **Session-stable system prompt for prefix caching** (2026-11-15, 4zrcin cache audit)
    `agent/session/runtime.go`, `agent/session/dependencies.go`,
    `exts/prompt/defaults.go`, `agent/session/prompt_test.go`.
    `resolveSystemPrompt` used `time.Now()` for the Environment `Current Time`
    field at the start of every run. A long-lived commander session therefore
    rebuilt a different system prompt on every wake, and the provider's prefix
    cache missed the entire history (first request of wake 2: 86k input,
    cache_read 0; subsequent requests in the same run hit 90%+ because the
    system was resolved once). The system now carries `Session Started`
    (Runtime creation time), and 4zrcin injects the current time in the new
    user turn, after the stable prefix. Test:
    `go test ./agent/session -run TestSystemPromptTimeIsSessionStable`.
    Rollback: restore the prior fork revision and rebuild the executor; no
    session data or ledger migration is involved.

13. **Accept 4zrcin-owned provider metadata** (2026-11-15)
    `pkg/config/options.go`.
    4zrcin stores `paused`, `tier`, `fallback`, `max_concurrency` and
    `api_keys` beside the harness fields in the operator's
    `~/.cyber/cyber.yaml`. A standalone `aiscan` (or a test that reads the real
    file) failed the strict config validator with
    `unknown configuration field llm.providers[0].paused`. The struct now
    accepts those keys and ignores them; 4zrcin's filtered per-host runtime copy
    still strips them, so provider behavior and secret handling are unchanged.
    Test: `go test ./cmd/aiscan -run TestInboxHostRejectsRemoteTransport`.

14. **Isolate configuration-precedence tests from operator state** (2026-11-16)
    `pkg/config/loader_test.go`.
    Changing only the working directory still overlays the real user
    `~/.cyber/cyber.yaml`. Environment fallback tests therefore inherited an
    active profile, failed on developer machines, and could print operator
    credentials in assertion output. Reuse the existing `isolatedContext`
    fixture for project, home, executable and environment discovery; supply
    only each test's synthetic environment through `Context.LookupEnv`.
    No provider selection or runtime configuration behavior changes. Tests:
    `go test ./pkg/config ./agent/session -count=1`.
    Rollback: restore the previous `pkg/config/loader_test.go`; no executable
    rebuild, configuration change or project migration is required.

15. **`feat(session): accept the control plane's evaluator goal on RunTurn`**
    (2026-11-18, 4zrcin evaluator goal contract)
    `agent/session/protocol.go`, `agent/session/session.go`,
    `agent/session/run_goal_test.go`.
    Root cause: the evaluator always derived its goal from the turn input text
    (`evaluator.NewLoopConfigWithInput` uses `provider.MessageText(input)`). That
    is right for a standalone agent, but a control plane that owns the intent
    has a short goal and an acceptance criterion that are separate from the
    executor's brief. Making the goal part of the prompt would leak the
    evaluator's instructions to the executor and let the evaluator judge the
    executor's own wording. `RunTurnRequest` now accepts the fork extension
    `type.googleapis.com/tianwu.RunGoal` with JSON
    `{"goal":"...","eval_rounds":"..."}`; `RunAOPTurn` carries it into
    `RunInput.EvalGoal` (and `EvalRounds` when the extension supplies pacing,
    overriding `AgentRunOptions.eval_rounds`). `session.go`'s eval branch uses
    that goal as `EvalLoopConfig.Goal` only when eval criteria is non-empty;
    `InitialInput` stays the turn message. An absent extension keeps the old
    input-derived goal and default 20-round ceiling exactly. `eval_rounds`
    additionally accepts a JSON number so a producer that models rounds as a
    count still delivers the goal.
    Tests: `go test ./agent/session -run 'TestTurnRunGoalExtension|TestRunAOPTurnRunGoalShapesEvaluatorGoal'`.
    The integration case drives `RunAOPTurn` through the real prompt resolver
    with a scripted provider and asserts both halves of the contract: the
    executor still receives the message, the evaluator receives the extension
    goal and ceiling, and the no-extension case keeps the input-derived goal and
    default ceiling.
    Rollback: remove the extension parsing/`RunInput.EvalGoal` override and
    rebuild the executor; old control planes never send the extension, so no
    data or ledger migration is involved.

16. **Disable the recap worker in the reference scan profile** (2026-11-18)
    `cmd/cyber-scan/profile.go`.
    Root cause: `exts/recap` installs a worker that summarizes on every
    `TurnEnded` event with an extra model call (`agent/recap/model.go`, max 256
    tokens). That call's usage is not reported in the turn's token usage, so a
    control plane that accounts per-run spend and pauses/exhausts on quota
    silently undercounts it. 4zrcin reviews work through its decision log and
    handoff receipts, not through recaps, so the reference scan profile no
    longer appends `recapext.New()` and the import is gone. The `exts/recap`
    package itself is unchanged, so embedders that want recaps can still
    compose it explicitly.
    Tests: `go test ./cmd/cyber-scan -run TestProfileDoesNotLinkRecapWorker`
    pins that the reference binary no longer links the recap package;
    `go test ./cmd/cyber-scan` and `go build ./...` cover the profile itself.
    Rollback: re-add the `recapext` import and `recapext.New()` to the session
    extension list in `cmd/cyber-scan/profile.go`; no configuration or stored
    data is affected.

17. **Declare external MCP servers as operator configuration** (2026-11-18)
    `exts/mcp/config.go`, `exts/mcp/config_test.go`,
    `cmd/cyber-scan/{config.go,extensions.go,ioa_composition.go,config_test.go,mcp_test.go}`;
    docs: `docs/mcp.md` (2026-11-30: its “not yet in the scan CLI configuration
    declaration” note corrected — this patch declared and assembled the
    section).
    Root cause: `exts/mcp` could expose MCP servers as native bash commands, but
    the reference distribution had no `mcp` configuration section and never
    composed the extension, so an operator had no way to enable it. MCP servers
    are per-deployment configuration, not a distribution capability. `exts/mcp`
    now declares config section `mcp` (json `mcpServers`, the same schema as MCP
    JSON config files), plus `Declare` for validation/`--init`/settings and
    `ReadConfig`; the cyber-scan composition root declares the section, reads it
    and appends the extension only when at least one server is configured. An
    absent/empty section leaves the extension graph identical to a build without
    MCP. The Hub's shared codec declares the section too (FORK entry "the
    guardrail mode live switch", `pkg/web/host/product_sections.go`): a
    Web-transport node takes the distributed document as its whole extension
    set, so an undeclared section would be stripped from every node it
    reaches.
    Tests: `go test ./exts/mcp ./cmd/cyber-scan -run 'TestConfiguration|TestExtensionsInstallMCPOnlyWhenServersAreConfigured|TestApplicationConfig'`.
    The config test pins raw and resolved decoding to the same server map and
    rejects unknown server fields; the composition test pins install-on-
    non-empty-only.
    Rollback: remove the `mcp` declaration/read and the composition append, and
    rebuild the executor; servers are external processes, so no data is
    migrated.

18. **Pluggable guardrail judges: Policy, LLM, hybrid, shadow and scope**
    (2026-11-18, 4zrcin P4-I guardrail judge)
    `exts/guardrail/{policy.go,policy_llm.go,policy_hybrid.go,runtime.go,extension.go,jev.go}`,
    `exts/guardrail/{admission_test.go,policy_llm_test.go,policy_hybrid_test.go,extension_config_test.go}`,
    `cmd/cyber-scan/{profile.go,guardrail_provider_test.go}`,
    `docs/configuration.md`, `docs/user/tools.md`.
    Root cause: guardrail's only judge was JEV and its stages were two bare
    function fields in `runtime.go`. The reference deployment needed a cheap
    OpenAI-compatible judge, a hybrid that escalates only uncertain cases to
    JEV, and a way to trial a judge without changing admission behavior
    (shadow) or to limit judgment by tool name (scope) and to fail explicitly
    (on_error). There was no shared abstraction, so any LLM code would have
    leaked into the JEV/runtime path.
    Shape: `Policy` (`Check`/`Confirm`) in `policy.go`; `jevPolicy` implements
    it (existing `check`/`confirm` methods remain, so `provider=jev` decisions
    are unchanged); `runtime.Admit` invokes only `Policy` and keeps the legacy
    function seam for the disabled provider. `policy_llm.go` is an
    OpenAI-compatible `/chat/completions` judge (temperature 0, max_tokens 128,
    non-streaming, 3s default timeout, semaphore 8, robust three-way parser
    accepting case/code fences/extra text/JSON confidence, redirects not
    followed) whose failures map to `on_error` (`allow`/`review` default/
    `block`) instead of surfacing provider errors; an on_error decision is
    marked with negative confidence and hybrid keeps it final.
    `policy_hybrid.go` escalates
    a LLM `REVIEW` or a low-confidence (`<0.7`) `ALLOW` to JEV and maps JEV
    `record`/`block`/`review` straight through; both stages are injected
    `Policy` values so unit tests never need a real JEV. New `guardrail` fields
    (`scope`, `allow_prefixes` safe-mode-only, `on_error`, `timeout`,
    `concurrency`, `shadow`, `llm.{base_url,model,api_key,temperature,max_tokens}`)
    are decoded/validated with readable Chinese reasons; JEV config fields are
    untouched. Admit order: scope filter (unmatched calls are not judged and
    emit no event) → Check/Confirm → emit the existing Decision/Review events →
    shadow (record and always allow) → safe-mode literal command-prefix
    allowlist → existing auto/safe handling. `on_error=allow` logs a WARN at
    load. `cmd/cyber-scan` constructs the shared JEV client for
    `provider=jev|hybrid` (or `jev.mode!=off`); `provider=llm` needs no JEV
    client or credentials. When the JEV response carries usage, guardrail
    publishes an AOP usage event (`Emitter=guardrail`) with the real tokens and
    never fabricates accounting when usage is missing.
    Judge accounting: the LLM judge previously reported no usage even though an
    OpenAI-compatible response carries a `usage` block, so referee token cost was
    invisible to the ledger for `provider=llm` and for the LLM stage of
    `provider=hybrid`. `policy_llm.go` now parses
    `prompt_tokens`/`completion_tokens`/`total_tokens` (plus
    `prompt_tokens_details.cached_tokens` and top-level cache counters when a
    gateway reports them) into `aop.TokenUsage` and publishes it through the
    injected reporter as an AOP usage event with `Emitter=guardrail-llm`. JEV
    keeps `Emitter=guardrail` (old-control-plane compatible), so the ledger
    classifies both as referee cost while separating the vendors. Hybrid
    publishes one event per stage and never merges them: one `guardrail-llm`
    event for its LLM request and, only when it actually escalates, one
    `guardrail` event for JEV. A missing usage block, a failed or unparsable
    judgment, and caller cancellation emit nothing; absent counters stay zero
    instead of being summed or estimated (the usage block is parsed separately
    from the verdict so malformed accounting cannot turn a completed judgment
    into a provider failure).
    Semantics amendment (2026-11-18, P6-M "uncertain means allow"): the LLM
    prompt was reduced from three options to `ALLOW` / `BLOCK: reason` only -
    default allow, and anything the judge cannot establish from the invocation
    itself is `ALLOW` (record); only clear and hard-to-recover damage to
    availability, data integrity or system configuration is `BLOCK`. `REVIEW`
    is no longer requested, but the parser keeps it for abnormal model output.
    Mapping now implements uncertainty-is-allow: an explicit `confidence` below
    0.7 maps to `ALLOW` regardless of the reported token; `REVIEW` without a
    confidence (or with a low one) also maps to `ALLOW`; an explicit `BLOCK`
    without a low-confidence signal stays `BLOCK`; only a high-confidence
    `REVIEW` is preserved (auto intercepts it, safe asks a human). Hybrid
    therefore escalates only an explicit `REVIEW`; a low-confidence ALLOW never
    triggers JEV. `on_error` is unchanged (default `review`): transport
    failures, timeouts, non-200 and unparsable answers are not silently
    allowed, and the configuration table distinguishes "uncertain => ALLOW"
    from "failure => on_error". JEV stays the harness-native implementation and
    is untouched in this amendment: no `jev.go` judgment or two-stage changes,
    hybrid only calls the existing `Policy`.
    Tests:
    `go build ./...`; `go vet ./exts/guardrail/... ./cmd/cyber-scan/...`;
    `go test ./exts/guardrail ./cmd/cyber-scan -count=1 -timeout 10m` covers a
    fake OpenAI server (ALLOW/BLOCK, abnormal REVIEW compatibility,
    uncertainty/confidence mapping, timeout/status/parse failures,
    three on_error states, concurrency cap, cancellation, redirect, oversized
    evidence), scope/shadow/allow_prefixes admission, hybrid escalation with
    two injected fake policies, provider enumeration, the LLM provider without
    a JEV capability, the hybrid credential gate, and JEV/LLM/hybrid usage
    reporting (fields, emitters, missing usage, failure/cancellation).
    Rollback: delete `policy_llm.go`/`policy_hybrid.go`, restore the
    `Policy`-free `runtime.go`/`extension.go` from the previous fork revision
    and rebuild; configuration with only the old fields stays valid, so no
    stored configuration or data migration is involved. For the accounting
    part alone, drop the LLM reporter assignment and the `usage` parsing and
    keep JEV's `usageReporter(stream, "guardrail")`; the extra usage events
    carry no persisted state.

19. **`docs(neutron): state the template-set default in the quick reference`**
    (2026-11-20, 4zrcin duplicate-submission cleanup)
    `tools/neutron/neutron.go`, `tools/neutron/neutron_test.go`.
    Root cause: `QuickReference()` listed `-t <path>` as "Extra template file or
    directory" and said nothing about the default, while the engine treats a `-t`
    load as the whole template set (`RestrictToTemplates` is set whenever
    templates were loaded). A control plane that has to know which templates run
    therefore restated the flag and its default inside its own dispatch prompt,
    creating a second copy of the tool contract that drifts as soon as either
    side changes. The quick reference now states that the given templates
    replace the built-in set and that omitting `-t` means the built-in set only;
    the example commands, the flags and the selection behavior are unchanged.
    Test: `go test ./tools/neutron -count=1`. The new
    `TestQuickReferenceStatesTemplateSetDefault` fails if that sentence is
    removed; the existing `TestUsageIsGeneratedFromNeutronFlags` flag assertions
    are kept.
    Rollback: restore the previous fork revision and rebuild the executor. This
    is quick-reference text only, so no session data, configuration or ledger
    migration is involved.

20. **`fix(session): accept both fork extension namespaces`**
    `agent/session/protocol.go`, `agent/session/scoperules_test.go`.
    The control plane renamed its fork namespace (`tianwu.*` → `4zrcin.*`),
    so every extension it sends now carries the new type URL while this file
    still matched only the old one — the host silently ignored WorkDir,
    ToolEnv and RunGoal again (workdir fell back to the agent process
    directory, evaluator goals fell back to input derivation, tool env
    vanished). Every fork extension parser now matches a URL list covering
    both generations; payloads are unchanged. Test:
    `go test ./agent/session -run 'TestForkExtensions|TestTurnScopeRules'
    -count=1`.

21. **`feat(scoperules): judge proxied HTTP against the control plane's test range`**
    `core/scoperules/`, `agent/session/protocol.go`, `exts/guardrail/scoperules.go`,
    `tools/proxy/hub.go`, `tools/proxy/mitm.go`, `tools/proxy/hub_traffic.go`,
    `exts/observe/extension.go`, `exts/proxy/extension.go`.
    The 4zrcin/4zrcin control plane sends the project's machine-matchable test
    range (manifest `scope_rules` JSON) as a per-turn fork extension
    (`tianwu.ScopeRules` / `4zrcin.ScopeRules`, mirrors 15/16/17). The session
    registers one set per session (`core/scoperules`, invalid sets are logged
    and ignored); the guardrail runtime implements the proxy's `ScopeJudge`
    seam: first-hit rule matching over method/host/path, miss falls to the
    default action. `record` rides only the flow's `TrafficVerdict` sidecar
    (one tool call fans out into many requests — journaling every record would
    flood the run journal); `review` holds the request on the ordinary
    pending-review lifecycle (synthetic tool `http.request`, operator answers
    through the existing guardrail Pending/Resolve RPC, expiry cancels);
    `block` short-circuits the exchange with a synthetic 403 that is itself
    captured; `shadow` judges and records but never holds or refuses. Only
    requests with a session attribution are judged; the outer CONNECT is not
    (relay-mode HTTPS only exposes the CONNECT host, so HTTPS coverage follows
    decrypt capture). A judgeless hub behaves byte-identically to before.
    Tests: `go test ./core/scoperules ./exts/guardrail -run TestJudgeScope
    ./tools/proxy -run TestScopeJudge ./agent/session -count=1`.
    Rollback: rebuild without the judge wiring (`SetScopeJudge` call) or with
    no `scope_rules` extension sent — both leave record-only behavior.

22. **`feat(web): the Hub becomes an embeddable library`** (2026-11-26)
    `pkg/web/host/host.go`, `pkg/web/hubapp/` (new), `cmd/cyber-harness/main.go`.
    The 4zrcin control plane embeds the Hub in-process (its single binary,
    4zrcin docs/rules.md), so the host must accept a listener the caller owns and the
    command's assembly must be importable. `webhost.Config` gains an optional
    `Listener`: when set, Serve accepts on it and ignores `Addr` (the 4zrcin
    console already owns a loopback listener; binding a second port would be a
    new failure surface). The command's assembly moved to `pkg/web/hubapp.App`
    — same flag surface, same codec/store wiring, same help text; the command
    is now a thin process shell calling it with a nil override, so its CLI
    behavior is unchanged, and an embedding caller passes its own listener via
    the override seam. Scan-node processes are untouched (they stay separate
    subprocesses in both modes; CYBER_EXCLUDE_TOOLS consumers live in
    cmd/cyber-scan, so in-process hosting never needs to set that variable
    process-wide).
    Tests: `go test ./pkg/web/host ./pkg/web/hubapp -count=1`; the command
    suite `./cmd/harness` passes except the two OrderLab fixture scenarios
    that require python on PATH (environmental, pre-existing).
    Rollback: revert — the command regains its inline assembly and the
    embedding form disappears.

23. **`feat(core): the capture node fences, audits and ships evidence`** (2026-11-26)
    `core/scoperules/`, `exts/guardrail/` (+ `tools/resources/guardrail_builtin.yaml`,
    `tools/resources/builtin_gen.go`, generated `guardrail_builtin_gen.go`),
    `core/artifactsync/` (new), `exts/observe/extension.go`.
    The remote capture node's minimal capability set (4zrcin docs/rules.md): fence
    judgment, guaranteed audit, evidence return.

    - **23a — CIDR rows** (`core/scoperules/hostMatches`): a rule host containing
      `/` parses as a CIDR prefix and matches the target's resolved address —
      IP-literal hosts directly, hostnames through a bounded, cached resolver
      (5 min TTL, 2 s timeout, 512 entries, negative results cached too). Every
      failure mode is a miss, never an invented verdict; an unparseable row
      falls back to the exact-hostname comparison (version-mismatch safety).
    - **23b — guaranteed audit** (`exts/guardrail`): a built-in corpus of
      destructive/exfiltration command patterns (rm -rf /, curl|sh, dd of=/dev/sd,
      mkfs, chmod -R 777 /, fork bomb, credential exfil) is audited
      unconditionally before the policy nil-check, scope filter and mode logic —
      a capture node without any provider still records the audit rows the
      control plane renders with the `builtin.` source badge. The corpus lives
      in `tools/resources/guardrail_builtin.yaml` (compiled at generation time,
      `go run ./builtin_gen.go` from `tools/resources`), ships in every binary
      form with no build tag — the audit duty is not a capability, unlike the
      template resources. The corpus only records; the call then flows through
      the normal policy path unchanged.
    - **23c — evidence sidecars** (`core/artifactsync` + `exts/observe`): a new
      observe kind `artifacts` ships changed case-directory files as
      `4zrcin.Artifact` JSON sidecars (path/kind/media_type/size/sha256/base64
      data) — process completions carry their snapshot diff, in-band file
      writes carry their hook content. Limits: 8 MiB per file, 16 files / 64 MiB
      per batch; `.zrcin` node metadata and deletions never ship. Old hubs
      ignore the unknown sidecar; old nodes never send it. This also fixes a
      latent bug: `observe`'s emit wrapped pre-built `*anypb.Any` sidecars in a
      second Any layer, so the control plane's exact-URL match could never see
      `4zrcin.TrafficVerdict` on the wire — pre-built Any sidecars are now
      appended directly.
    Tests: `core/scoperules` (CIDR hit/miss/IPv6/resolver cache), `exts/guardrail`
    (no-policy guaranteed audit, shadow survival, corpus table),
    `exts/observe` (sidecar round trip, `.zrcin` exclusion, single-Any wire
    shape). Rollback: revert; the control plane keeps working without the
    sidecars (shared-filesystem path untouched).

25. **`feat(node): the capture recipe announces itself in the hello`** (2026-11-26)
    `cmd/cyber-scan/recipe_default.go` / `recipe_capture.go`, `agent_transport.go`.

    4zrcin docs/rules.md's capability routing input: the capture recipe appended
    `scan-capture` to the registration hello's capabilities; the full recipe
    appended nothing, so an absent marker keeps reading as full and every
    binary built before this change routes exactly as it did. The choice is
    now the `--capture-only` runtime flag, per launch. The control
    plane (zrcin 15c4830..) consumes the marker through ListAgents →
    nodeProber.Health → the fleet badge, and keeps implicit dispatch (an
    intent that names no node) off capture-only nodes while honouring an
    explicit operator placement. Verified end-to-end with two local
    processes: the capture node's hello carries the marker, the fleet
    interface reports it, implicit dispatch is refused at 409 with the
    routing reason, and an explicitly placed intent dispatches (202).
    Tests: both recipe forms green. Rollback: revert — full form is
    byte-identical in behavior.

24. **`feat(tools): the capture recipe - resources and engines compile out`** (2026-11-26)
    `tools/resources/` (two-file mode), `cmd/cyber-scan/` (recipe split), test
    forms.

    - **Resources two-file mode** (4zrcin docs/rules.md): `template.go` (the generated
      472K engine-template bundle) gained a recipe build tag, and an empty
      twin `resources_empty.go` provided the same single private
      `loadEmbeddedConfig` returning nil for the stripped build — the public
      surface (`Init/Set/Config`) untouched and every consumer compiling
      unchanged. The generator emitted the tag, so re-syncing could not drop
      it. `guardrail_builtin_gen.go` stayed tag-free: the guaranteed audit
      corpus ships in every binary form. `resources_test.go` was excluded
      from the stripped build (it asserts embedded-bundle behavior).
      Superseded: the recipes are runtime modes now and this plumbing is
      deleted.
    - **Engine recipe boundary** (4zrcin docs/rules.md): the scan-capture binary
      compiled an empty engine block — `engineExtensions` had a full twin and
      an empty twin, and `discovery.go`/`scanner_catalog.go` gained empty
      capture twins, so the scanner/proton/discovery extension packages and
      the gogo/spray/zombie/neutron/katana chains behind them never linked
      into that build. Measured at the time: full scan 185 MB -> capture
      158 MB (-15%). The traffic proxy, the guardrail (with the guaranteed
      audit) and the evidence sidecars stay. The hub connection still
      resolves through `CYBER_CYBERHUB_*` env/config; the CLI flag groups
      owned by the engine extensions were compiled out with them. Superseded:
      the empty block is a runtime skip now
      (`--capture-only`), the binary keeps its size from the linker-level
      twins' removal, and the flag surface is the full catalog in both modes.
    - **Test forms**: the CLI/scanner-catalog test files that assert the full
      recipe's surface were excluded from the capture build (that binary
      genuinely had no `scan` subcommand or scanner catalog); shared test
      helpers moved to an untagged `cli_helpers_test.go`;
      `TestScannerManifestTags` unchanged (the noconsole smoke stays
      build-only, as the gate designed). Also fixed the pre-existing
      `cmd/audit` module's stale go.sum (its own module; a tidy was missing
      after the fingers bump).
    Tests: green for the touched packages in every build form of the time;
    full tree built in all three. Rollback: revert — the default build never
    changes.

25. **`docs(fork): the control plane is zrcin`** (2026-11-26)
    `FORK.md` only — no harness code changes.
    The 4zrcin repository renamed its identity (`cmd/tw` → `cmd/zrcin`,
    `TW_*` env vars → `ZRCIN_*`, the per-project `.tw` metadata directory →
    `.zrcin`, theme utility prefix `tw-*` → `zrcin-*`). This file's prose and
    the `cmd/tw-gate` sync command were updated to match; the fork module
    (`github.com/c1ayooo/cyber`), the branch name (`tianwu/fixes`) and the
    legacy `tianwu.*` type URLs stay as they are — patch 20 keeps both
    extension namespaces recognized. Patch numbers 22/23 are reserved for the
    control plane's embedding work (webhost `Listener`, 4zdesign/03 §11 P5); 24
    is the egress proxy.

26. **`feat(session): a turn seed materialises the case for nodes without a shared filesystem`** (2026-11-26)
    `agent/session/protocol.go`, `agent/session/seed.go` (new), `agent/session/session.go`,
    `agent/session/seed_test.go` (new).
    A control plane on another machine cannot expect the node to see its case directory, and
    prompts reference those paths. `RunTurnRequest` gains the `4zrcin.CaseSeed` fork extension
    (JSON-in-Any, both `tianwu.*`/`4zrcin.*` namespaces recognized like WorkDir):
    `{"files":[{"path":".zrcin/context.json","mode":420,"data":"<base64>"}]}` with paths
    relative to the turn's workspace. `executeRun` applies the seed after `applyTurnWorkDir`
    and before the turn runs: parent directories created, files written atomically (temp +
    rename), mode masked to permission bits (default 0600). Safety: absolute paths, `..`
    segments and existing symlinked ancestors are refused; a seed without a workspace fails
    the turn; limits: 8 MiB per file, 1024 files / 64 MiB per request (the file count carries a default project's 44-file case; the byte budget is the real boundary).
    A malformed payload rejects the turn at `RunTurn` ("FAILED_PRECONDITION") instead of
    silently dropping the inputs. An absent extension changes nothing.
    Tests: `go test ./agent/session -run 'TestTurnCaseSeed|TestApplyCaseSeed' -count=1`
    (both namespaces, apply/modes, escapes/absolute/symlink, limits, missing workspace).
    Rollback: revert — old control planes never send the extension.

27. **`feat(artifactsync): the handoff files ship, everything else under .zrcin stays private`** (2026-11-26)
    `core/artifactsync/artifactsync.go`, `core/artifactsync/artifactsync_test.go` (new),
    `exts/observe/artifact_internal_test.go`.
    `skipsArtifact` used to exclude the whole `.zrcin` directory. A node without a shared
    filesystem never got its declared facts or notes back, so the control plane's ledger ingest
    could not settle the run. The rule is now default-deny: only `.zrcin/facts.jsonl` and
    `.zrcin/worker-note.md` ship; `auth`, `identity.json`, `aop-session.json`, offsets,
    cursor-repair files and any future file stay excluded, and nothing nested deeper ships.
    Tests: `go test ./core/artifactsync ./exts/observe -count=1` (table over the allowlist;
    the sidecar round trip now ships the two handoff files and still refuses `auth`).
    Rollback: revert — old nodes never enable the `artifacts` kind, and the two extra files
    are plain sidecars the control plane may ignore.

28. **`feat(observe): the artifacts kind is self-sufficient`** (2026-11-26)
    `exts/observe/extension.go`, `exts/observe/artifact_internal_test.go`,
    `pkg/config/options.go`.
    `--observe artifacts` parsed but subscribed to no hook: the sidecars ride the
    process-completion snapshot diff and the in-band file writes, which were only subscribed
    for the `processes`/`files` kinds, so an artifacts-only node shipped nothing. `artifacts`
    now subscribes to those hooks itself and emits a carrier event only when it actually
    carries artifacts (a completion that changed nothing publishes no event); the file hook
    likewise publishes its observation only when the kind asks for observations or the write
    carries sidecars. Existing combinations (`processes,artifacts`, `files,artifacts`,
    `processes,files,artifacts`) keep their exact behaviour. The `--observe` help text lists
    `artifacts`.
    Tests: `go test ./exts/observe -run 'TestArtifacts' -count=1` (the full matrix plus an
    artifacts-only case: carrier with sidecars on change, nothing on a no-op completion).
    Rollback: revert — the flag was inert alone, so no working configuration changes.

29. **`feat(scoperules): one domain row covers the bare host and every subdomain`** (2026-11-26)
    `core/scoperules/scoperules.go`, `core/scoperules/scoperules_test.go`.
    The control plane's fence moves to allowlist semantics (4zrcin spec #1): a domain row
    must fence the domain itself, not only its subdomains. `hostMatches` now strips the
    legacy `*.`/`.` prefixes and compares bare-host-or-subdomain, so an exact host row, a
    `*.host` row and a `.host` row all match the identical set — the control plane
    canonicalizes those spellings onto the bare domain on save and the engine agrees. The
    base-host exclusion the wildcard forms used to carry is deliberately gone. The row cap
    rises to 512 (`maxRules`), mirroring the control plane's raised `MaxScopeRules`.
    Also fixed a latent test bug: `manyRules` closes the JSON array itself, so the old
    "too many rows" case appended a second `]}` and failed on JSON syntax instead of the
    row cap — the cap had never actually been exercised.
    Tests: `go test ./core/scoperules ./exts/guardrail -run TestJudgeScope
    ./tools/proxy -run TestScopeJudge -count=1` (host-form table over the three spellings
    in/out/leak/suffix-domain; the 512-row set parses, 513 is refused; the guardrail and
    proxy judge suites stay green under the new semantics).
    Rollback: revert — the control plane still sends rows the previous engine judges
    (exact-host rows just fence fewer requests), and no wire shape changes.

30. **`feat(scoperules): the default miss refuses and carries default_missed`** (2026-11-26)
    `core/scoperules/scoperules.go`, `core/scoperules/scoperules_test.go`,
    `exts/guardrail/scoperules.go`, `exts/guardrail/scoperules_test.go`.
    The allowlist fence's fallback is fixed (4zrcin spec #1 工单5): out-of-range
    traffic is refused and the ASSET — not the request — goes to the operator.
    `Verdict` gains `default_missed` (JSON, absent on a hit and on every
    pre-patch sidecar), set by `Judge` on the fallback branch; `JudgeScopeRequest`
    routes a default miss through the quiet path (sidecar only, no hold, no
    Decision/Review event) instead of the pending-review lifecycle. Holding
    was wrong three ways: it blocked the whole run for a decision that cannot
    admit the asset, a concurrent twin was refused anyway, and approving one
    request left the asset out of range. Explicit rule rows keep their
    event-backed hold (review) and refuse (block) semantics — those are
    verdicts the operator wrote by hand. The traffic sidecar JSON gains the
    optional flag; old control planes ignore it.
    Tests: `go test ./core/scoperules ./exts/guardrail ./tools/proxy -count=1`
    (the miss marks the flag and refuses immediately without events; the
    explicit review row still holds and resolves, sidecar without the flag;
    the no-operation-id refusal now exercises an explicit row; proxy and
    session suites unchanged).
    Rollback: revert — misses go back to holding on the pending lifecycle,
    and the control plane's flag-based routing simply never fires.

31. **`feat(globalfence): the instance's red lines fence every project`** (2026-11-26)
    `core/globalfence/` (new), `core/scoperules/scoperules.go` (+ `HostMatches`
    export, `JudgeConnect`, `JudgeSessionConnect`, `JudgeConnectHostForm` test),
    `agent/session/protocol.go` (+ `turnGlobalFence`, both namespaces),
    `exts/guardrail/{runtime.go,scoperules.go,scoperules_test.go}`,
    `tools/proxy/{hub.go,mitm.go,scope_judge_test.go}`.
    The instance fence (4zrcin spec #1 工单3): command patterns that never
    execute and domains that are never reached, on every project and node the
    instance drives. The control plane sends the set every turn as
    `4zrcin.GlobalFence` (both namespaces); the session registers it per
    session like the project scope rules, so a save takes effect next round
    without a restart and remote nodes are covered like any fence.

    - **Command deny** judges in `Admit` after the guaranteed audit and before
      every policy concern: a `deny` red line refuses even with no provider
      (its Decision event carries the `global.<id>` reason prefix the control
      plane badges); a `review` red line holds the call on the ordinary
      approval lifecycle. Uncompilable patterns are refused at registration —
      a pattern that failed at match time would silently stop fencing.
    - **Domain deny** wins before the project fence in `JudgeScopeRequest`:
      a project row allowlisting a denied domain still cannot reach it. The
      refusal publishes a Decision (hits are rare; the audit row is worth its
      journal line) and the sidecar names `global:<id>`.
    - **CONNECT tunnels** gain `JudgeConnect` (the `ScopeJudge` interface
      grows the method): the instance fence judges fully; the project fence
      judges its host form only — rows match on host alone (a method/path row
      refines decrypted inner requests, not the tunnel), CIDR rows match
      literal IPs directly and hostnames through the cached resolver, and an
      unmatched tunnel refuses under the allowlist default instead of passing
      unjudged. In relay mode this host-form pass/fail IS the fence.
    Domain matching delegates to the exported `scoperules.HostMatches`, so a
    domain row in either list means the identical thing to the matcher. Old
    control planes never send the extension; absent sets fence nothing.
    Tests: `go test ./core/globalfence ./core/scoperules ./exts/guardrail
    ./tools/proxy ./agent/session -count=1` (parse/switch/idempotency/
    unknown-session table; command deny+review through `Admit` with the
    resolve dance; global-domain wins over a project allowlist; CONNECT
    host-form table and the tunnel refusal paths).
    Rollback: revert — no extension is sent, nothing registers, and every
    judge path is byte-identical to before.

32. **`feat(webshell): manage shells through the control plane's ledger`** (2026-11-26)
    `cmd/cyber-scan/extensions.go`, `go.mod` (requires the standalone
    `github.com/c1ayooo/4zwebshell` module: `webshell/` protocol library,
    `tools/` typed tools, `extension/` assembly).
    The scan product installs a webshell tool set (`webshell_list`,
    `webshell_register`, `webshell_exec`, `webshell_files`, `webshell_info`,
    `webshell_remove`). The ledger and the sealed credential live in the
    control plane; the tools read one shell's connection material from the
    participant API with the run's own identity (`$ZRCIN_AGENT` /
    `$ZRCIN_AUTH` — the same face that already hands out access material) and
    run the operation in the scan process, so the traffic leaves the node that
    hosts the run. What an operation observed is posted back to the ledger.
    A turn without a session identity makes the tools unavailable rather than
    guessing a URL.
    The protocol is not copied into this fork: the module is the one source,
    and both 4zrcin and this fork consume it through a local `replace`.
    Tests: `go test github.com/c1ayooo/4zwebshell/...` (protocol, sealing, the
    tool face against a fake control plane and a fake target shell).
    Rollback: drop the extension line and the `require`/`replace` from
    `go.mod`; no other package imports the module.

33. **`feat(scoperules): the verdict travels verbatim, and child sessions inherit the fence`** (2026-11-26)
    `tools/proxy/{hub.go,mitm.go,scope_judge_test.go}`, `exts/guardrail/{scoperules.go,scoperules_test.go}`,
    `core/scoperules/{scoperules.go,scoperules_test.go}`, `core/globalfence/{globalfence.go,globalfence_test.go}`,
    `agent/subagent/sessionexec/tool.go`.
    The judge's answer reaches the traffic sidecar whole. `proxy.ScopeDecision` gains `Verdict`
    (`*scoperules.Verdict`); `judgeRequest` records the judge's own verdict under the canonical
    flow id instead of reconstructing `{action, rule_id, reason}` from the decision — which is
    exactly what dropped `default_missed` on the wire and silently disabled the control plane's
    asset-pending flow for real traffic (the flag existed only in synthetic tests). A judge that
    answers without a `Verdict` (stub judges) reconstructs the old three fields byte-identically.
    Also fixes the patch-31 assembly slip: `exts/proxy` did not compile — the `ScopeJudge`
    interface demanded `JudgeConnect` while the judge implemented `JudgeScopeConnect`; the
    interface and the call site now say `JudgeScopeConnect`.
    Child sessions inherit the fence. The control plane registers per session at `RunTurnRequest`
    time, a channel the subagent tool's freshly minted session ids never see, so a delegated
    direction judged nothing. `scoperules.InheritSessionRules` / `globalfence.InheritSessionRules`
    copy the parent's parsed set to the child slot at session open (read-only after Parse; an
    unregistered parent inherits nothing); a child living across a rule edit keeps the set it was
    born with, which is the honest reading of "registered for that session".
    Tests: `go test ./core/scoperules ./core/globalfence ./exts/guardrail ./tools/proxy ./agent/session ./agent/subagent/... ./exts/proxy -count=1`
    (a real proxied default miss keeps `default_missed` in the sidecar; the bare-stub
    reconstruction is unchanged; inherit tables in both core packages; the miss decision carries
    the verdict verbatim).
    Rollback: revert — decisions carry no `Verdict`, the proxy reconstructs as before, and
    delegated directions fence nothing again.

34. **`feat(scoperules): a page's own static subresources pass the allowlist fallback`** (2026-11-26)
    `tools/proxy/mitm.go`, `core/scoperules/scoperules.go`, `exts/guardrail/{scoperules.go,scoperules_test.go}`,
    `tools/proxy/scope_judge_test.go`.
    Under the allowlist fence every third-party script, stylesheet, image or font a page pulls by
    itself queued a pending asset the operator had to wave through. The synthetic call now carries
    the request's `Sec-Fetch-Dest` as a passive hint; a default miss on a passive request
    (`script`/`style`/`image`/`font`) is rewritten to `{record, passive}` — forwarded, journaled in
    the traffic view, never routed to the approval flow. Explicit rule rows and the instance fence
    keep full semantics; navigations (`document`) and API calls (`empty`) stay deliberate, and a
    client without the header (curl, wget) is never passive. The synthetic 403 body now also names
    the verdict reason and a `pending` flag, so the model reading its tool output can stop retrying
    an unadmittable host without a round trip.
    Tests: same command (passive miss records without events; an explicit block row beats the
    passive hint; a deliberate request under the same rules stays a miss; the refusal body carries
    reason and pending).
    Rollback: revert — passive subresources queue pending assets again and refusals return to the
    bare `error`/`host` body.

35. **`feat(guardrail): command red lines judge command-like calls only`** (2026-11-26)
    `exts/guardrail/runtime.go`, `exts/guardrail/scoperules_test.go`.
    The instance fence's command patterns matched every tool call's argument text: a write tool
    whose content quoted a blocked command held the call for review — every report mentioning
    `rm -rf /` became a pending approval. A red line is a statement about commands; `Admit` now
    judges the command lists only when the call IS one — a bare string argument, or an object
    carrying one of the documented command fields (`command`/`cmd`/`script`/`input`/`code`,
    matched the way encoding/json fills a tool's own field: keys fold case, a later key
    overrides an earlier one — the exact-key lookup this entry first shipped let
    `{"Command":"rm -rf /"}` execute past every red line; closed r10 lane D).
    The guaranteed builtin audit stays unconditional (it records, it does not judge).
    Tests: same command (the write-tool negative through `Admit` — no denial, no events — beside
    the bare-string positive; the existing command fence dance keeps passing).
    Rollback: revert — patterns judge every tool call's text again.

36. **`fix(proxy): the control plane's own calls are platform plumbing`** (2026-11-26)
    `tools/proxy/{hub.go,mitm.go,scope_judge_test.go}`, `exts/proxy/extension.go`,
    `cmd/cyber-scan/profile.go`.
    Under an enforced allowlist fence every attributed request missed the rule
    table unless the target was on it — including the executor's own
    bookkeeping calls to the control plane (`POST /api/intents/{id}/run`, the
    facts API): the pre-patch-30 judge held each one for review, so a
    direction spent its whole turn feeding the operator an endless approval
    queue, one approved call per step. The proxy now knows the control
    plane's host — the agent server URL's host, wired through the proxy
    extension config — and treats requests naming it as platform plumbing:
    forwarded unjudged and uncaptured, before any judge or capture state
    exists (capturing them leaked their Authorization headers into the
    traffic view). When the control plane itself lives on loopback, the whole
    loopback family counts as the platform; a public control-plane host
    matches exactly. Deliberate: a deny row naming the control plane cannot
    take effect through the proxy — the platform must always reach itself
    (the fence is a statement about the target range; 4zrcin docs/architecture.md §10.10 already
    defers node isolation).
    Tests: `go test ./tools/proxy ./exts/guardrail ./exts/proxy ./agent/session ./agent/subagent/... ./core/scoperules ./core/globalfence -count=1`
    (an exempted call forwards 200 with an empty flow store and no sidecar;
    a node without that control plane still refuses the same host; every
    pre-existing judge test keeps passing).
    Rollback: revert — the executor's own calls are judged like target
    traffic again.

37. **`feat(globalfence): the default-allow list — infrastructure the operator always permits`** (2026-11-27)
    `core/globalfence/{globalfence.go,globalfence_test.go}`,
    `exts/guardrail/{scoperules.go,scoperules_test.go}`.
    The fence's order is deny → project → fallback, which made every
    infrastructure name the executor legitimately reaches — DNS/DoH
    endpoints, passive intel sources like crt.sh — queue a pending asset per
    project, per spelling, forever. The instance fence gains an allow
    domain list (`enabled_allow_domains` / `allow_domains`, same host
    shapes as the deny list): judged after the deny list and before the
    project fence, a hit is recorded and forwarded with the
    `global.allow:<id>` sidecar — no Decision event, no pending asset, no
    hold. The deny list still wins when both name the host: a red line is a
    statement about the target range and outranks infrastructure. Child
    sessions inherit the allow list with the rest of the fence.
    Tests: `go test ./core/globalfence ./core/scoperules ./exts/guardrail ./tools/proxy ./agent/session -count=1`
    (allow hit + subdomain coverage; deny outranks allow on the same name;
    the disabled switch judges nothing; the guardrail judge records the
    global-allow sidecar before the project fence).
    Rollback: revert — infrastructure names queue pending assets again.

38. **`fix(evaluator): count evaluator tokens in run usage`** (2026-11-20, follow-up 2026-11-21)
    `agent/evaluator/evaluator.go`, `agent/evaluator/loop.go`, `agent/evaluator/loop_test.go`,
    `agent/provider/openai.go`, `agent/provider/anthropic.go`.
    The evaluator's model calls cost tokens that the turn's usage never
    counted, so a control plane accounting per run underreported every
    evaluated run. Evaluate/call now return usage; retries within one
    evaluation add up, the failure path is accounted too, and finish
    overwrites TotalUsage once. Two nil results stay nil: nothing invents a
    0. The follow-up records `usage_missing` in the turn usage detail when
    the evaluator's answer carries no usage, and a 64-bit fingerprint of
    the answering model as `eval_model_hash` — a missing entry and a fix
    that did not run looked identical. Observation only; the accounting
    semantics are unchanged. The two provider adapters carry the matching
    change. Tests: `go test ./agent/evaluator ./agent/provider -count=1`.
    Rollback: revert — evaluator tokens leave the run usage again.

39. **`feat(aopws): a close frame with a fixed reason before the connection closes`** (2026-11-20)
    `pkg/aopws/stream.go`, `pkg/aopws/stream_test.go`.
    The commit carries no body; this entry is read from the control plane's
    contract (4zrcin docs/architecture.md §7). A turn whose connection drops before
    `turn_ended` fails, and the error has to say who closed it. The writer
    now sends one close frame carrying a fixed enumerated reason before it
    closes; the client keeps the code and the text instead of collapsing
    them into EOF. One extra frame per connection teardown; no new fields,
    nothing enters the run journal. The control plane marks the
    host-closed case as implemented and awaiting a live confirmation.
    Tests: `go test ./pkg/aopws -count=1`. Rollback: revert — a host-side
    close reads as a transport error again.

40. **`fix(ioa): ioa send refuses its own session; the direct send can be switched off`** (2026-11-22)
    `tools/ioa/commands.go`, `tools/ioa/commands_test.go`,
    `exts/ioa/client/assets/cyber/okf/runtime/ioa-send.md`.
    A session could `ioa send` to itself. `send` now fails when the
    recipient is the current session and asks for another one.
    `CYBER_IOA_SEND_DISABLED=1` (environment or session tool env) turns the
    direct send off, which is how the control plane routes communication
    through its own ledger. The `ioa-send` document now states that the
    first argument is the recipient and that the current session is the
    sender. Tests: `go test ./tools/ioa -count=1`. Rollback: revert.

41. **`fix(curl,bash): TLS version switch and POSIX drive paths`** (2026-11-20)
    `core/tool/run_command.go`, `core/tool/run_command_test.go`,
    `tools/curl/curl.go`, `tools/curl/parse.go`.
    The built-in curl did not accept `--tlsv1`, `--tlsv1.0` … `--tlsv1.3`; it
    now sets the minimum handshake version the way real curl does and still
    rejects an unknown version. On Windows, bash maps `/c/...` to `C:\...`
    only for the program name and leaves ordinary arguments alone.
    `tools/curl/client.go` and `tools/curl/client_test.go` carry part of
    this change and are listed with #3. Tests:
    `go test ./core/tool ./tools/curl -count=1`. Rollback: revert.

42. **`chore(lint): lint findings and formatting`** (2026-11-24)
    `core/tool/run_command_windows.go`, `aop/mux_lifecycle_test.go`,
    `exts/scanner/prompt_cyber_test.go`, `exts/scanner/skills/skills_test.go`.
    A `#nosec G702` justification on the fixed `taskkill` fallback, and
    spelling or alignment in three tests. No behavior. Rollback: revert.

43. **`refactor(mcp): the alias bash-conflict rule is one function`** (2026-11-28, 4zrcin P2 / 4zdesign/19 已决 20)
    `exts/mcp/extension.go`, fork-owned additions `exts/mcp/alias.go`, `exts/mcp/alias_test.go`.
    Cause: the rule lived only inside `Extension.Load`, so a control plane that
    edits MCP configuration (4zrcin's settings save) accepted aliases the scan
    then refused at node start ("conflicts with a bash builtin or keyword").
    The check moves to the exported `ValidateBashAlias` (fork-owned file, pure
    addition) and `Load` calls it; the check and its error text are unchanged.
    Regression: upstream's `TestAliasRejectsBashNamespaceConflictsBeforeConnecting`
    passes unchanged, and `go test ./exts/mcp -run TestValidateBashAlias` pins
    the helper. Rollback: inline the check in `Load` again and delete the two
    new files.

44. **`feat(fence): the built-in non-executable list judges command text`** (2026-11-29)
    `exts/4zfence/builtin.go`, `exts/4zfence/admission.go`, `exts/4zfence/commandkey.go`,
    `exts/4zfence/globalfence/globalfence.go`,
    `tools/resources/guardrail_builtin.yaml`, `tools/resources/builtin_gen.go`,
    `tools/resources/guardrail_builtin_gen.go`; tests and docs:
    `exts/4zfence/builtin_test.go`, `exts/4zfence/scriptcontent_test.go`,
    `exts/4zfence/commandkey_test.go`, `exts/4zfence/redline_test.go`,
    `exts/4zfence/commandfence_test.go`,
    `exts/4zfence/testdata/acceptance_samples.json`,
    `exts/4zfence/globalfence/globalfence_test.go`.
    Cause: the guaranteed-audit corpus (patch 23b) only recorded — the engine
    shipped no factory hard fence at all. The corpus becomes the built-in
    non-executable list: 21 deny rows refuse outright, 12 review rows hold on
    the ordinary approval lifecycle (no bound runtime fails closed), judged
    on the fence's tool.before hook before the instance fence and every
    policy concern, for command-like calls only. Each row carries action,
    category, desc and hit/miss assertion samples; the generator validates
    the action/category closed sets, compiles every pattern and asserts every
    sample at generation time, and emits the row table (`GuardrailBuiltinRows`)
    the control plane imports for the fence page. Judgment runs the pattern
    over the raw text AND a normalized form (`norm` in `commandkey.go`:
    lower-case, empty quotes and backslash gluing removed) — the stricter
    verdict wins across the two passes, ties keeping the raw pass, for the
    built-in list, the instance red lines and the project content axis alike.
    Executing a local script (interpreter + positional file, or a path-like
    first word) reads the first 16 KiB inside the workspace (lexical and
    symlink-checked) and judges its content against the built-in list and the
    instance bans, the Decision reason carrying a "（命中于脚本内容）" marker;
    `globalfence.Parse` accepts `builtin_enabled`/`builtin_disabled` (absent
    keys = factory defaults, everything on). Deny refusals carry the
    platform-control message with the category phrase; audit reasons stay the
    raw `builtin.<id>` form.
    Tests: `go test ./exts/4zfence/... ./tools/resources/` (per-row corpus
    table, bypass and 70+ normal-command tables, script content with the
    workspace boundary and the 16 KiB cap, switch payloads, two-pass merge,
    denial/reason channels). The acceptance corpus rows the change made stale
    were updated to the new semantics (see the git commit). Rollback: revert
    — `admission.go` returns to the record-only audit and `commandkey.go`
    loses `norm`; no protocol, storage or ledger migration is involved.

45. **`feat(fence): review rows meet the judge before their hold`** (2026-11-29)
    `exts/4zfence/admission.go`, `exts/4zfence/policy/policy.go`,
    `exts/4zfence/policy/policy_llm.go`, `exts/4zfence/policy/policy_hybrid.go`,
    `exts/4zfence/policy/jev.go`; tests and docs:
    `exts/4zfence/reviewrow_test.go`, `exts/4zfence/policy/policy_llm_test.go`.
    Cause: a review row held for a human even when a judge was configured, so
    a routine command that merely matched a red-line row sat out the whole
    review timeout while the judge that could have cleared it was idle.
    Shape: `reviewRow` in `admission.go` is the one hold every review row
    walks (built-in rows, instance red lines, explicit project command rows;
    script-content and normalized-second-pass hits included). With a judge
    configured and in scope it asks the judge first, handing the matched
    row's reason as hit context — ALLOW passes with a record decision whose
    reason names the row, REVIEW holds with the judge's reason riding into
    the approval, BLOCK refuses with both; deny rows never reach the judge,
    the project section's DEFAULT review still refuses-and-queues, and a
    failed call follows the fence section's `on_error` (default review).
    Without a judge the hold is byte-for-byte the old path. `HitContextPolicy`
    is an optional `Policy` capability (`CheckHit`): the LLM judge carries the
    hit in its prompt's evidence block, hybrid passes it down both stages and
    keeps the on_error-answer-stays-final rule, the JEV stage names it in the
    context; a judge without the capability is judged blind through `Check`.
    Shadow judges and records but never enforces a red line: the trial
    verdict is recorded and the row holds. The review decision an instance
    red line submits is now ACTION_REVIEW, the same shape the built-in rows
    and the project table already submit. No upstream file, protocol message
    or configuration key changes.
    Tests: `go test ./exts/4zfence/... ./exts/guardrail/... ./tools/resources/`
    (13 review-row judge cases: allow/hold/refuse composition, no-judge
    parity, on_error table, deny rows skip the judge, project explicit vs
    default-missed, script-content marker, normalized second pass, scope,
    shadow, capability fallback) plus the LLM prompt carrying the hit ahead
    of the untrusted data while the plain stages carry none.
    `make check-fork` verdict unchanged.
    Rollback: revert — `reviewRow` collapses back into the three SubmitReview
    call sites and `HitContextPolicy` deletes; no stored state involved.

46. **`feat(proxy): ingress lease auth — the hub is not the host's pipe`**
    (2026-11-29, registered 2026-11-30; commit 060bfb24, follow-up d97d6d35)
    `tools/proxy/ingress.go`, `tools/proxy/ingress_connect_test.go` — both
    fork-owned additions.
    Root cause: the proxy hub forwarded any unauthenticated local caller
    unjudged, counting it as "the host's own plumbing" — with an explicit
    block row just as passably as without one, so a released tool call left a
    standing hole around the fence. `Hub.LeaseAuth` admits only requests
    whose Proxy-Authorization names a live correlation lease (the per-call
    credentials the egress path hands the tool); everyone else gets HTTP 407.
    Installed at the composition root via `SetProxyAuth(hub.LeaseAuth)`, so
    the fence judges everything that leaves through the hub. The follow-up
    applies the CONNECT refusal with capture off as well (FA-02).
    Tests: `go test ./tools/proxy` (unauthenticated 407, stale lease 407, live
    lease forwards; CONNECT refused without capture).
    Follow-up (2026-11-30, branch `fix/egress-lease-credential`): the gate
    locked out the scan pipeline itself. `egressURL` (`tools/proxy/config.go`,
    hook +4) issued the lease as a bare username; the proxyclient library
    behind spray/zombie/gogo/neutron sends no `Proxy-Authorization` for a
    user-only userinfo (its `setBasicAuth` requires a password), so every
    scan probe hit this gate with empty credentials and got 407 — the V3
    fake-target run dropped from 2 fingerprints (pre-gate `bc2a5608`) to 0,
    while curl, which transmits username-only basic auth, kept passing.
    `egressURL` now issues username with an explicit empty password, the one
    credential form every client transmits; the gate, the token and the lease
    lifetime are unchanged. Regression:
    `tools/proxy/egress_lease_test.go` (fork-owned addition) pins the seam —
    a URL straight from `Hub.Egress` through the proxyclient client chain
    must forward through `LeaseAuth`; red on the bare-username form (the
    userinfo-shape assertion fires first; with it relaxed the probe fails at
    the gate with `proxy CONNECT failed: 407`).
    Second follow-up (2026-11-30, the urllib half): an empty password is not
    "the one credential form every client transmits" — Python's stdlib urllib
    guards the header with `if user and password`, so every urllib call a
    model's script made through the agent's shell still got 407 (found by
    `cmd/harness`'s OrderLab smoke test once its `python` lookup was fixed,
    #54). `egressURL` now issues the token with a fixed non-empty filler
    (`tools/proxy/lease_credential.go`, fork-owned): not a secret, stripped
    before forwarding, and the gate still reads the username only. The shape
    assertion in `egress_lease_test.go` requires both halves non-empty; the
    OrderLab smoke test is the urllib proof end to end.
    Rollback: revert — unauthenticated local callers forward unjudged again.

47. **`feat(fence): the project command fence judges commands on targets and
    content`** (registered 2026-11-30; commit 475a4d48)
    `exts/4zfence/scoperules/commandscope.go`,
    `exts/4zfence/scoperules/commandscope_test.go`,
    `exts/4zfence/scoperules/scoperules.go`, `exts/4zfence/admission.go`,
    `exts/4zfence/commandfence_test.go` — all fork-owned files.
    Root cause: the project fence's command rows need a command-side judge of
    their own — a command's targets (host forms, addresses, CIDR boundaries,
    file positions) and its content decide whether a row applies, so an
    executor's bash call is judged against the project's explicit rows with
    `rule=<id>` verdicts before the plain policy stage. This entry records
    that judge as its own building block; earlier entries only described the
    HTTP side of the scope rules (#21, #33, #34).
    Tests: `go test ./exts/4zfence/...` (commandfence and commandscope cases:
    target extraction, dotted names, CIDR boundaries, file positions).
    Rollback: revert — command rows stop matching; HTTP scope rules unchanged.

48. **`feat(proxy): per-session egress routing for project proxies
    (4zrcin.EgressProxy)`** (registered 2026-11-30; commits 04ff5010,
    70d00838, 8d3cc223, b6134b6c)
    `aop/payloads/egressproxy.go`, `core/egress/{dial.go,egress.go}`,
    `exts/4zfence/egressroutes/`, `exts/4zfence/egressproxy_test.go` —
    fork-owned additions; the upstream hook `agent/session/protocol.go`
    (parsing the `4zrcin.EgressProxy` anypb sidecar each turn) is registered
    under #21 / the E3 round.
    Root cause: the control plane sends each project's manifest proxy as a
    per-turn `4zrcin.EgressProxy` extension; the node binds the session's
    outbound calls to that proxy via the fence extension's own route table
    (`egressroutes.Store`), so different projects on one node do not share an
    egress and a disabled draft reaches the session as `Enabled=false`.
    Precedence at the proxy hub stays `单次调用 > 项目代理 > 节点默认 > 直连`.
    Tests: `go test ./core/egress ./exts/4zfence/... ./agent/session ./tools/proxy`.
    Rollback: revert — the sidecar is ignored by old binaries; sessions fall
    back to the node default.

49. **docs: corrections to match the fork, and the registry itself**
    (2026-11-30, 4zrcin spec 28 ticket 09)
    `docs/mcp.md` (see #17), `docs/user/web.md` (the “default observe
    tools,commands,processes,files,http” claim corrected: kinds come only
    from `--observe`, OTel-enabled nodes without an explicit list get
    `tools,commands,processes`, `files` is never a default),
    `docs/arsenal-bundles.md` and the `Makefile` `embed-arsenal` target (the
    generated bundle spec now lands in `pkg/assembly` — `-output pkg/assembly
    -package assembly` — where `EmbeddedBundle` lives; `cmd/cyber-scan` keeps
    only `main.go`), `docs/record.md` (the chunked `aop.file` read-back is
    marked upstream-only: this fork's node answers file reads with `file
    operation is unavailable`, only `Upload` is wired). The 2026-11-29 rules
    bump's regenerated `tools/resources/data/{neutron,http}.bin` are
    registered as generated data under the 4ztemplates entry above —
    `make check-fork STRICT=1` failed on them before this entry.
    The 4zrcin gate now carries the matching guard (`cmd/zrcin-gate`
    `guardEmbeddedHubStatic`): a release build refuses an engine checkout
    whose `web/static` is not clean, so `make frontend`/`make full` in the
    engine checkout can never leak an admission-free session page into a
    shipped binary.
    Rollback: revert the doc edits; nothing behavioral.

50. **`feat(scanner): the verify/sniper workers' usage reaches the run's stream`**
    (2026-11-30, 4zrcin ticket 29 #07 engine side)
    `exts/scanner/usage.go`, `exts/scanner/usage_test.go` — fork-owned
    additions; the upstream hook replaces the worker closure with one call.
    - hooks: `exts/scanner/extension.go` (1 — the inline worker closure moves
      to the fork-added `usage.go` and the call replaces it, so the file's
      cumulative added total drops 15 → 10; the earlier "Rule hot reload"
      entry covers the same path)
    Root cause: a verify/sniper task runs through `Registry.Execute` →
    `agent.RunTask` without a Runtime session, so the subagent's own events
    carry a random session/turn id; the Hub drops every frame it cannot
    resolve (`forwardAOPFrame`), and the worker closure threw the result's
    `TotalUsage` away besides. Measured on an isolated instance: the fake
    model logged the verify request with usage, the Hub stored zero rows for
    the subagent session, and the run journal had no usage line for it. The
    control plane's classification (`ScanIntelOf`, by emitter) was already
    written against the guardrail `UsageReporter` contract and stayed inert.
    Shape: the worker seam (fork-added `scanWorker`/`reportWorkerUsage`)
    republishes the task's total usage as one canonical usage event under the
    calling turn's session and turn ids, with the worker name as the emitter;
    missing usage stays missing (no event without real counters, none on a
    failed task, none without a canonical stream). Hub behavior is unchanged:
    unregistered subagent sessions stay out of chat history (pinned by test),
    and an event shaped as published routes through the existing task-turn
    registration to the run session. Shell side needs no change.
    Tests: `go test ./exts/scanner ./pkg/web/service` (usage identity,
    emitter, counters; missing-usage/error/nil-stream stay silent; routing by
    caller turn; unroutable subagent frames stay dropped). End-to-end on an
    isolated instance with a local fake model: the run journal gains
    `kind=scan_intel_usage` rows and `GET /api/usage/breakdown` fills its
    `scan_intel` buckets (4zrcin shell build with the classification lane).
    Rollback: restore the inline worker closure in `extension.go` and delete
    `usage.go`; no stored state involved.

51. **`feat(scan): the sniper's research status rides the Loot event`**
    (2026-11-30, same ticket, second engine-side gap)
    `aop/payloads/research.go`, `aop/payloads/research_test.go`,
    `tools/scan/research.go`, `tools/scan/research_status_test.go` — fork-owned
    additions; the upstream hooks are the `EmitLootCtx` sidecar parameter and
    its one call-site argument.
    - hooks: `tools/toolargs/base.go` (6), `tools/scan/command.go` (2 — the
      #6 flag hook plus the call-site argument)
    Root cause: `runSniperPass` stores `research_status` in `loot.Data`, but
    `emitLoots` forwards only `verification_status` and the upstream Loot
    message has no field for the research outcome — the control plane
    structurally cannot count fingerprint-intel queries and records the count
    as unknown with a reason.
    Shape: the fork payload `4zrcin.ResearchStatus` (JSON-in-Any, stdlib +
    anypb like every payload) is attached to the fingerprint loot's event as
    an extension sidecar; `EmitLootCtx` gains variadic extras appended to the
    event's extension list (correlation ref first, extras after); a loot
    without a research status carries none. Consumers that do not know the
    sidecar ignore it — old control planes see byte-identical Loot rows.
    Counting the sniper attempts on the control-plane side is a shell change,
    tracked in the ticket report for the supervisor.
    Tests: `go test ./aop/payloads ./tools/scan ./tools/toolargs` (round trip
    in both namespaces, foreign/malformed sidecars refused; the fingerprint
    loot carries status=info, the vuln loot none). Rollback: drop the
    variadic parameter, the call-site argument and the payload file; Loot
    events return to `verification_status` only.

52. **Isolate the remaining config tests from the operator's home** (2026-11-30)
    `pkg/config/loader_test.go`, `cmd/agent/main_test.go`.
    #14 isolated the precedence tests, but two tests added since reach the
    chain's last layer through the real home: `TestFullPriorityChain` built
    its `Option` without a `Context`, and the agent's one-shot test parsed
    options from the real environment. On a machine whose operator
    `~/.cyber/cyber.yaml` carries product keys, both failed with "unknown
    configuration field guardrail". The priority chain now runs from
    `isolatedContext`; the one-shot runs with `HOME`/`USERPROFILE` pointed at
    an empty directory. No executable changes.
    Tests: `go test ./pkg/config ./cmd/agent -count=1`.
    Rollback: restore the two test files.

53. **The scratch-directory tests hold on every platform** (2026-11-30)
    `tools/curl/client_test.go`.
    b5a7c19d (#3) made curl create a missing parent directory before writing
    an output file or a cookie jar, and proved it with `-o /tmp/f.json`
    resolved under the working directory. That expectation is true only on
    Windows, where a POSIX path is rooted but not absolute. On Linux the
    argument is the machine's real `/tmp`: the tests failed there and left
    `/tmp/f.json` and `/tmp/jar.txt` behind on every run, while the behavior
    they were written for was intact (`createFile` and `writeCookieJar` both
    run `MkdirAll`). The tests now cover a relative path and an absolute path
    on every platform, and keep the POSIX-rooted case as a Windows-only
    subtest. No executable changes.
    Tests: `go test ./tools/curl -count=1`.
    Rollback: restore the previous test file.

54. **The OrderLab tests run where `python` is `python3`** (2026-11-30)
    `cmd/harness/orderlab_test.go`.
    The harness tests start the OrderLab fixture with a literal `python` and
    send `python dev.py status` through the agent's command channel, so a
    machine exposing only `python3` fails both tests before any assertion
    runs. The lab now resolves the interpreter once (`python3`, then
    `python`; neither skips the lab with the reason), starts `dev.py` with
    that path and names it in the command sent through the agent. Two more
    machine dependencies surfaced once it started: the fixture builds its own
    go.mod, so the lab forwards `GOPROXY`/`GOSUMDB` beside the cache paths
    (the isolated environment otherwise falls back to proxy.golang.org
    whatever the machine's proxy is); and `dev.py`'s single JSON answer is
    read from stdout, with the Go build's "downloading" lines on stderr kept
    for the error text (the merged output failed the parse on the first run
    against a cold module cache). No executable changes.
    Tests: `go test ./cmd/harness -run 'TestUserOrderLabFixtureContract|TestUserIOALongTaskRuntimeSmoke' -count=1`.
    Rollback: restore the previous test file.

55. **The interop fixture test skips without the frontend package** (2026-11-30)
    `aop/wire_test.go` (the `aop` module; run it as `cd aop && go test ./...`,
    the root module's `go test ./...` does not reach it).
    `TestInteropFixtureMatchesProtoBinaryAndProtoJSON` compares the Go wire
    forms with `web/frontend/cyber-ui/packages/aop/fixtures/interop.json`.
    That fixture is the frontend package's own output, and the package is not
    part of this repository (no tracked file under it, none in history), so on
    a clean clone the test failed with "no such file or directory" — on the
    baseline and on the mainline alike — and took the module's result red with
    it. An absent fixture is now a skip that names where it comes from; any
    other read error stays fatal. No executable changes.
    Tests: `cd aop && go test ./...`.
    Rollback: restore the previous test file.

56. **The arsenal install suite skips when GitHub is not usable** (2026-11-30)
    `tools/arsenal/arsenal_tool_test.go`.
    The `TestE2E_*` install tests download release archives from GitHub over
    HTTPS. On a network where that path is not usable each one waited out its
    15–75 s client timeout — or the test deadline on a path that accepts the
    TCP connection and then stalls — and failed on the network, not on the
    code, three minutes per full run. `skipNetwork` now probes once per test
    binary with a real HTTPS round trip (HEAD `https://github.com/` within
    five seconds; a TCP connect is not enough, see above) and skips with the
    probe's error. The guard that needs no network (`TestE2E_InfoShowsDocsHint`)
    keeps running through `skipE2E`. `-short` and the linux/amd64 rule are
    unchanged. No executable changes.
    Tests: `go test ./tools/arsenal -run TestE2E_ -count=1 -v` (skips with
    the reason where GitHub is unusable, downloads where it is not).
    Rollback: restore the previous test file.
- **the scanner libraries pin their 4z maintenance branches (2026-12-01, 4zrcin 37 #02)** — the engine and the shell both replace gogo/v2, spray and zombie with the c1ayooo mirrors. Tickets 03–06 add typed runtime interfaces to these libraries, so each mirror now carries a `4z/additions` branch: the upstream commit 4zrcin pinned, plus a `FORK.md` registry and an empty `pkg/additions.go` placeholder — no behavior change. The pins move from the mirror `master` commits to those branch heads (these are the ticket-02 values; the current table is in the "three lanes are integrated" entry below):
  - `github.com/chainreactors/gogo/v2` → `github.com/c1ayooo/gogo/v2 v2.15.1-0.20261130182032-cb43706a3cbc` (branch `4z/additions`, base `a278b33d8744`; registry at the repo root, placeholder `v2/pkg/additions.go`; pin at ticket 02)
  - `github.com/chainreactors/spray` → `github.com/c1ayooo/spray v1.3.3-0.20261130182038-ff0fd353cbdc` (branch `4z/additions`, base `7ce7b850d447`; registry `FORK.md`, placeholder `pkg/additions.go`; pin at ticket 02)
  - `github.com/chainreactors/zombie` → `github.com/c1ayooo/zombie v1.3.1-0.20261130182038-a1dacb870cbf` (branch `4z/additions`, base `0d0df6fa50f5`, the tip of upstream's `fix/v1.3-outputch-race` branch rather than `master`; registry `FORK.md`, placeholder `pkg/additions.go`; pin at ticket 02)
  - manifests: `go.mod`, `go.sum`
  - Tests: each library's own full test command and its base-commit failures are recorded in its `FORK.md`; the engine's `go test ./...` and `make check-fork STRICT=1` pass on this pin.
  - Rollback: restore the previous require/replace versions in `go.mod` and `go.sum`; the library branches are additive and can stay.
- **the spray pseudo-command sees the instance finger engine (2026-12-01, 4zrcin 37 #04)** — `spraycore.RunWithArgs` (the model-facing `spray` command) calls `option.Prepare` → `LoadDynamicFingers` → `pkg.LoadFingers`, which rebuilt `pkg.FingerEngine` from the resource bytes and dropped the sdk-injected engine and its instance fingerprints. The spray fork's `pkg.LoadFingers` now prefers a per-call copy of a live source registered with `pkg.SetFingerSource` (falling back to the resource rebuild when none is set); the copy carries the native finger slices and socket group, so `--finger-file` and URL files appended by `LoadDynamicFingers` stay on the copy and do not leak into the sdk's live container or the next call. The 4zgears spray module registers its current container through `InstallFingerSource`, and the scan assembly calls it once. The source is a closure, so every sdk `Reload` is visible on the next command instead of pinning the container that existed at registration time. The `scan` pipeline path is unchanged: it already re-applied the current container before each execute.
  - hooks: `tools/scan/engine/set.go` (1)
  - manifests: `go.mod`, `go.sum` (`github.com/chainreactors/spray` → `github.com/c1ayooo/spray v1.3.3-0.20261130202907-523cc211cf14`; `github.com/chainreactors/sdk/spray` → `github.com/c1ayooo/4zgears/spray v0.0.0-20261130203024-031cefa134d4`; pin at ticket 04)
  - tests: `go test ./tools/scan/engine -run TestSprayCommandSeesInstanceFingerChanges -count=1` (add / second add / delete / rewrite / `--finger-file` / no-residue next call); `go test -race ./exts/4zrules/... ./tools/scan/engine/... ./tools/spray/...`; `make check-fork STRICT=1`
  - Rollback: drop the `InstallFingerSource` call and restore the previous `spray`/`sdk/spray` pins; the spray command rebuilds from resources again and the instance fingers disappear from it.
- **the spray pseudo-command sees the instance POCs (2026-12-01, 4zrcin 37 #05)** — `BuildPlugin` (`--poc`) loaded the POC templates from `LoadConfig("neutron")` or `--poc-config` on every call, never from the sdk neutron engine, so hot-added instance POCs were missed, a deleted one kept running and an overridden built-in used its old version. The spray fork's `LoadPocTemplates` now uses a live source registered with `pkg.SetPocSource` (a fresh slice; the per-call `--poc-config` directory is parsed and compiled onto the same slice, directory first so an explicit id wins), the 4zgears spray module registers `set.Neutron.Get` through `InstallPocSource`, and the scan assembly calls it once when a neutron engine exists. Without a source the function calls the upstream `LoadNeutron`/`LoadNeutronTemplatesFromDir`, so standalone behavior is unchanged.
  - hooks: `tools/scan/engine/set.go` (3 added here; the file's cumulative total is 15 with #04, #06 and #11b)
  - manifests: `go.mod`, `go.sum` (`github.com/chainreactors/spray` → `github.com/c1ayooo/spray v1.3.3-0.20261130210818-58340f39ee0b`; `github.com/chainreactors/sdk/spray` → `github.com/c1ayooo/4zgears/spray v0.0.0-20261130210925-c9a45a5d779d`; pin at ticket 05)
  - tests: `go test ./tools/scan/engine -run TestSprayCommandSeesInstancePocChanges -count=1` (add / second add / delete / built-in override / `--poc-config` per-call + no-residue); `go test -race ./exts/4zrules/... ./tools/scan/engine/... ./tools/spray/... ./tools/neutron/...`; `make check-fork STRICT=1`
  - tests and docs: `exts/4zrules/rules_test.go` (the live-set reads take the brick lock, so the pre-existing `Get`/`RemovePocs` race is not reported under `-race`; no production behavior change)
  - Rollback: drop the `InstallPocSource` call and restore the previous `spray`/`sdk/spray` pins; the spray command loads POCs from the resource bytes again.
- **the spray_proton and found_keys keys are engine-supplied (2026-12-01, 4zrcin 37 #08)** — the generator only emitted 15 keys, so `spray --keys` and the spray proton extraction fell back to the spray library's own embedded `spray_proton.bin`/`found_keys.bin` (an upstream snapshot: 156 found_keys instead of the rules repo's 158). The main generator now parses `spray/proton/**` and `found/keys/**` into two more keys, the `cyber` default needs list carries them, and `defaultConfigs` puts them in the spray config map; `resources.Set.SprayConfig` therefore returns the engine bytes for both, and the spray library's provider-first `LoadConfig` never reaches its embedded fallback. The instance layers for both kinds live in the spray fork (`pkg/additions_proton.go`, `pkg/additions_proton_test.go`); the end-to-end proof is the engine's `tools/scan/engine/hot_spray_resources_test.go`.
  - hooks: `tools/resources/templates_gen.go` (3 added), `tools/resources/resources.go` (9 cumulative; 1 added here), `tools/resources/template.go` (12 generated lines)
  - generated data: `tools/resources/data/spray_proton.bin`, `tools/resources/data/found_keys.bin`
  - tests: `go test ./tools/resources`; `go test ./tools/scan/engine -run TestSpray(Rule|Common|Proton|FoundKeys|PerCall) -count=1`; `go test -race ./tools/scan/engine/... ./tools/spray/... ./tools/resources/...`
  - Rollback: remove `spray_proton`/`found_keys` from the generator case/needs and the spray extras, delete the two `.bin` files and regenerate `template.go`; the spray library falls back to its embedded `.bin` again.
- **found_filter_ext/found_filter_dir and the proton instance layers are wired (2026-12-01, 4zrcin 37 #11a)** — the generator already emitted the two filter keys, but nothing called `file.SetFilters`, so they were dead data. The SDK proton `Config.Load` now merges the instance template layer (`github.com/chainreactors/sdk/proton` additions: `AddInstanceTemplate`/`RemoveInstanceTemplate`/`SetInstanceTemplates`/`InstanceTemplates`, category `keys`/`spray`) into the resource templates before the CLI tag/id filters, with the instance id winning; the same fork-owned file holds the extension and directory filter layers (`AddInstanceFilterExt`/`SetInstanceFilterExts`/… and `…FilterDir`) and `ApplyFileFilters(provider)`, which parses `found_filter_ext`/`found_filter_dir` into `file.FilterConfig`, merges the instance entries and calls `file.SetFilters`. The proton command calls `sdkproton.ApplyFileFilters(c.resourceProvider)` before `sdkproton.NewEngine`, so the walk-level deny/skip lists are live on every call. The spray extract instance layer lives in the spray fork (`pkg/additions_extracts.go`), and the extract proof runs through `spray --extract`.
  - hooks: `tools/proton/command.go` (6 added here; the file carries 9 in total with the earlier provider hook)
  - manifests: `go.mod`, `go.sum` (`github.com/chainreactors/spray` → `github.com/c1ayooo/spray v1.3.3-0.20261130235408-6bab7d8a1397`; `github.com/chainreactors/sdk` → `github.com/c1ayooo/4zgears v0.3.4-0.20261130235642-1ee3bd5bcbbe`; pin at ticket 11a)
  - tests: `go test ./tools/proton -run 'TestE2E_ProtonInstance|TestE2E_ProtonTemplatePathPerCall' -count=1`; `go test ./tools/scan/engine -run TestSprayExtractInstanceChanges -count=1`; `go test -race ./tools/proton/... ./tools/scan/engine/... ./tools/spray/... ./exts/proton/...`; `make check-fork STRICT=1`
  - Rollback: drop the `ApplyFileFilters` call and the `mergeInstanceTemplates` hook; restore the previous spray/sdk pins. The filter keys stay dead and the instance templates/filters disappear.
- **library review fixes and their pins (2026-12-01, 4zrcin 37 #24)** — the library forks' review found one cross-library blocker (`mask.SpecialWords` was replaced by zombie's keyword load, dropping spray's built-in spray_common keys) and five should-fix items. The libraries now merge the shared mask map instead of replacing it, keep a foreign `parsers.ZombieMap` alias on live-template withdrawal, reject a malformed extract regexp instead of panicking, hand out deep copies of the extract layer, index the extract built-ins in load order, snapshot the neutron tables and the three poc/finger switches per call, and do not publish an instance-only port table before the first load. The engine's `hot_lib_layers_test.go` asserts the integrated set keeps both libraries' built-in and instance keywords in one process and that `--poc` leaves no global flags.
  - tests: `go test ./tools/scan/engine -run 'TestLibrariesShareMaskKeywordsWithoutWiping|TestSprayPocDoesNotLeakGlobalFlags' -count=1`; `go test github.com/chainreactors/gogo/v2/pkg github.com/chainreactors/gogo/v2/core -count=1`
  - manifests: `go.mod`, `go.sum` (`github.com/chainreactors/spray` → `github.com/c1ayooo/spray v1.3.3-0.20261201010828-4643f0fa8078`; `github.com/chainreactors/zombie` → `github.com/c1ayooo/zombie v1.3.1-0.20261201010839-f693ef667653`; `github.com/chainreactors/gogo/v2` → `github.com/c1ayooo/gogo/v2 v2.15.1-0.20261201010853-1d3236903308`)
  - tests and docs: `tools/scan/engine/hot_lib_layers_test.go`
  - Rollback: restore the three library pins and delete the test file; the library-side fixes are additive and can stay.

- **Three lanes are integrated (2026-12-01, 4zrcin 37 #29)** — `integrate/37-ab` (the A+B pre-integration of #23) merged C's `feat/37-07-tracer-dicts` here; 20/16/13 work on this tree. The current pin table (identical in both `go.mod` files):
  - `github.com/chainreactors/gogo/v2` → `github.com/c1ayooo/gogo/v2 v2.15.1-0.20261201010853-1d3236903308`
  - `github.com/chainreactors/spray` → `github.com/c1ayooo/spray v1.3.3-0.20261201010828-4643f0fa8078`
  - `github.com/chainreactors/zombie` → `github.com/c1ayooo/zombie v1.3.1-0.20261201010839-f693ef667653`
  - `github.com/chainreactors/sdk` → `github.com/c1ayooo/4zgears v0.3.4-0.20261201013037-7e1e612b6e67`
  - `github.com/chainreactors/sdk/gogo` → `github.com/c1ayooo/4zgears/gogo v0.0.0-20261201013037-7e1e612b6e67`
  - `github.com/chainreactors/sdk/spray` → `github.com/c1ayooo/4zgears/spray v0.0.0-20261201013037-7e1e612b6e67`
  - `github.com/chainreactors/sdk/zombie` → `github.com/c1ayooo/4zgears/zombie v0.0.0-20261201013037-7e1e612b6e67`
  - manifests: `go.mod`, `go.sum`
  - the pins in the #02/#04/#05/#11a entries above are the values at those tickets; a rollback starts from the current `go.mod` and goes back to the group before the ticket in question.
  - the merge combines the registered hooks only: `tools/scan/engine/set.go` still carries 15 added lines, and `tools/scan/engine/ports.go`, `tools/toolargs/preserve.go` stay fork-owned.

- **the name-flag split and the tool seams (2026-12-01, 4zrcin 37 #30)** — `PreserveFlagValues`'s dictionary predicate was applied to every file flag, so a file whose name equals a built-in dictionary (`spray -f common`) was silently turned back into the name and the tool read the built-in dictionary; the rule-name flags (`-r`/`-R`/`--append-rule`, `scan --rule`) were still path-rewritten. The dictionary preserve now uses `-d`/`--dict` only; a second preserve with `namedRule` (`spraypkg.Rules`) keeps rule names; `./name` and absolute paths remain files. `--append` is spray's `AppendFile` (a file, read by `LoadFileToSlice`), so it is not in the rule-name set and keeps its resolved path; a file named after a built-in rule (`--append filebak`) stays a file. The spray/scan commands expose a package-level `runSprayArgs`/`executeScan` seam so the tool tests observe the args the real `Run` hands to the library. `tools/toolargs/preserve_test.go` covers nil/empty/repeated/`=`/next-flag/non-dictionary values.
  - hooks: `tools/scan/command.go` (11 added cumulative; 2 preserve calls + the seam), `tools/spray/spray.go` (7 added cumulative; 2 preserve calls + the seam)
  - fork-owned files: `tools/spray/additions_dicts.go`, `tools/scan/additions_dicts.go`, `tools/toolargs/preserve.go`, `tools/spray/additions_args_test.go`, `tools/scan/additions_args_test.go`
  - tests: `go test -race ./tools/toolargs/... ./tools/spray/... ./tools/scan/... ./tools/zombie/... ./exts/4zrulescmd/... ./exts/4zrules/...`; `make check-fork STRICT=1`
  - Rollback: restore the single preserve call with the full file-flag sets in both tools, remove `namedRule`/the rule calls and the two seams; the C1 regression returns.

- **the brick refuses a nameless or rule-less fingerprint (2026-12-01, 4zrcin 37 #36b)** — `exts/4zrules`'s `parse` (fork-owned) now rejects an entry whose name is empty or whose `rule` list is empty, with the reason `fingerprint N needs a name and a rule`; the shell's `Put`, upload and import already refused the same sample, and the parity table now checks it on both sides. The change is inside the fork-owned `exts/4zrules` package (no upstream file changed, no hook budget). Test: `go test ./exts/4zrules -run TestAFingerprintNeedsANameAndARule`.

57. **Recon credentials ride the shared document** (2026-12-01, 4zrcin ticket 14)
    `pkg/web/host/product_sections.go` (fork-owned file; no upstream hook).
    The passive-recon section was node-only, so a saved source key reached the
    node only through a process restart: the Hub codec refused `recon`, the
    control plane's push never carried it, and the scan read its own runtime
    file once at startup. `productSections` now declares
    `passiveconfig.Section()`, so the Hub document accepts the section and
    UpdateConfig distributes it; the node's existing graph reload rebuilds the
    profile from the pushed snapshot, and the next passive call reads the new
    key. `gateway` was already a shared codec section; the shell's push payload
    now includes it too (shell-side change, not this repository).
    Tests: `go test ./pkg/web/host -run TestSharedCodecCarriesReconSectionAndTheNextProfileReadsIt`.
    Rollback: remove the one section from `productSections`; the shell then
    classifies the save as restart-gated again.
57. **The node carries an operator-selected tool bundle** (2026-12-01, 4zrcin 28 #11)
    `pkg/assembly` already embeds a bundle selected by `bundle.yaml`, but the
    `scan` target the shell forwards to ignored `ARSENAL_EMBED`, so an embedded
    node was only reachable through `make standard`. `scan` now runs the same
    `embed-arsenal` prerequisite and adds the `arsenal_embed` tag, and the
    output suffix follows the Go target so a Windows cross build writes
    `cyber-scan.exe`. A fork-owned `pkg/assembly/toolkit_manifest.go` validates
    an operator manifest against the engine catalog before anything is
    downloaded (unknown names, empty selections, and tools without an artifact
    for the target fail with names); the shell's build calls it before the
    engine's embed step.
    `arsenal list` marks a binary restored from the bundle with `#` instead of
    `*`, reading the provenance the manager already records in its install
    manifest; a missing or unreadable manifest keeps the plain marker. The
    `.gitignore` learns the `pkg/assembly` asset paths the P6 move left behind.
    - hooks: `tools/arsenal/arsenal_tool.go` (3)
    - manifests: `Makefile`, `.gitignore`
    - fork-added files: `tools/arsenal/source.go`,
      `pkg/assembly/toolkit_manifest.go`, `pkg/assembly/embedded_tools_test.go`
    - tests and docs: `tools/arsenal/source_test.go`,
      `pkg/assembly/toolkit_manifest_test.go`, `docs/arsenal-bundles.md`,
      `exts/skills/assets/runtime/arsenal.md`
    - Tests: `go test ./tools/arsenal ./pkg/assembly -count=1`;
      embedded offline: `go test -tags arsenal_embed ./pkg/assembly -run
      TestEmbeddedToolsRunOffline`; `make check-fork STRICT=1`
    - Rollback: drop the scan prerequisite/tag, the toolkit manifest file and
      the source marker; `arsenal list` returns to `*` for every installed tool.

- **the ops node executor (2026-12-01, 4zrcin tickets 35-05/06/08/09)** — the product
  depends on the new 4zops module for the node-side request/response executor.
  The library is the protocol layer; the engine imports only
  `github.com/c1ayooo/4zops/extension`, which adds one hidden native command
  (`ops`) to the operator command channel.
  - hooks: one — `agent/session/protocol.go` marks the AOP direct-command
    channel with the fork-owned `coretool.WithOperatorCommand` context marker;
    the new `core/tool/operator.go` defines that marker. The ops command
    requires the marker, so a model bash session cannot drive it; no session
    title or other caller-supplied string is part of the decision. The fork-owned
    `pkg/assembly/extensions.go` holds the one import, the assembly line, the
    `HiddenCommands: []string{"ops"}` row, and the PTY `WithOpener("ssh", …)` /
    `WithOpener("file", …)` options that install the 4zops SSH terminal and file
    transfer sources; the PTY router itself is upstream and unchanged.
  - manifests: `go.mod`, `go.sum`, `cmd/audit/go.mod`, `cmd/audit/go.sum` (the
    nested audit module's go.mod was re-tidied only because the engine's
    changed indirect dependency set moved; it needs no 4zops replace and does
    not import the assembly).
  - tests: `go test ./core/tool ./agent/session ./exts/pty ./pkg/assembly ./pkg/internal/architecture -count=1`;
    `make check-fork STRICT=1`. The PTY-source seam test is
    `exts/pty/sshsource_test.go` (new file, still registered here).
  - Rollback: drop the `opsext` import, the assembly line, the `HiddenCommands`
    row, and the 4zops require/replace from the root go.mod; delete the
    `core/tool/operator.go` marker and its one call; the node's `!ops` command
    is unknown and the shell reports `node_unsupported`.

- **PTY monitor final flush (2026-12-01, 4zrcin ticket 35-14)** — an ops file
  transfer writes its progress and Done frames in one burst and the session
  exits inside one monitor interval. The registry's `MonitorFrom` final drain
  then races the router's `Wait` goroutine that deletes the stream mapping; the
  drain's mapping check lost, so the client saw a stream that closed with no
  result. The fix serializes monitor pushes and the end-of-stream flush through
  one lock and sends the buffered tail before `Closed`.
  - hooks: `exts/pty/router.go` (net negative: the inline monitor body is one
    call to the fork-owned method).
  - fork-owned new files: `exts/pty/monitor_stream.go` (the monitor and final
    flush) and its test `exts/pty/monitor_stream_test.go` (a burst that ends the
    session before the first poll must still arrive before `Closed`).
  - Tests: `go test ./exts/pty -count=1`; `make check-fork STRICT=1`.
  - Rollback: restore the inline `MonitorFrom` call and `Wait` goroutine in
    `exts/pty/router.go`; delete the two new files. Terminal and file streams
    return to dropping output that lands in the last interval.

59. **`fix(fence): strict verdict parsing for the LLM judge`** (2026-12-09,
    4zrcin engine-1/1b)
    The judge answer must be a bare one-line verdict or a complete strict
    JSON object; the three-way enum (allow, review, block) matches exactly,
    never by substring. Truncated replies, surrounding prose, missing fields
    and out-of-enum values route to the existing on_error failure default,
    which is unchanged. Cause: the lenient parser scraped the first verdict
    word out of prose, read `not_allowed` as ALLOW through substring
    matching, and handed a truncated JSON's remainder to that same prose
    scan — a truncated or mis-worded verdict could be silently read as a
    release. `decision()`'s uncertainty mapping (confidence-less REVIEW →
    record; explicit high-confidence REVIEW kept for hybrid escalation and
    safe mode) is untouched.
    - fork-owned files only: `exts/4zfence/policy/policy_llm.go`; tests
      `exts/4zfence/policy/policy_llm_test.go`,
      `exts/4zfence/policy/policy_hybrid_test.go`. No upstream hook.
    - Tests: `go test ./exts/4zfence/... ./exts/guardrail -count=1`.
    - Rollback: restore the lenient parser and the substring
      `verdictAction`; the malformed-answer failures above return.

60. **`feat(fence): session-free instance red line judges on the Set`**
    (2026-12-09, 4zrcin engine-3)
    `(*Set).JudgeCommand(text)` / `(*Set).DomainHit(host)` /
    `(*Set).AllowDomainHit(host)` are the exported judges; the Store's three
    same-named methods look up the session's Set and delegate, behavior
    unchanged (a missing session and an empty Set both hit nothing). Cause:
    the shell re-checks candidate assets against the project's instance red
    line holding only the WireSet — it has no session, so the per-session
    methods were unreachable for it.
    - fork-owned files only: `exts/4zfence/globalfence/globalfence.go`; test
      `exts/4zfence/globalfence/globalfence_test.go`. No upstream hook.
    - Tests: `go test ./exts/4zfence/globalfence -count=1`.
    - Rollback: inline the match loops back into the Store methods and drop
      the Set-level exports.

61. **`feat(session): the operator side question answers from a snapshot`**
    (2026-12-09, 4zrcin engine-2-impl)
    One question about a running session's current context, answered by one
    tool-less completion over a read-only message snapshot: no main-line
    writes, no turn interruption, no model failover chain. The input budget
    is window − output reserve − guard (borrowed from ARTEX sidequestion
    request.go); over budget, tool results are elided oldest first with a
    visible placeholder and the count rides in the answer; still over budget
    is the typed ErrSideQuestionBudget. History is caller-supplied and
    stateless; the main system prompt is re-derived through
    Runtime.resolveSystemPrompt. Budget ownership (per-run quota) stays
    with the control plane. Namespace refusals carry structured codes the
    control plane branches on instead of matching message text (2026-12-09,
    4zrcin sideq-s2): the extension maps `errors.Is` sentinels onto
    SIDE_QUESTION_BUDGET / SIDE_QUESTION_OUTPUT_LIMIT (typed
    ErrSideQuestionOutputLimit) / SIDE_QUESTION_NO_PROVIDER (typed
    ErrSideQuestionNoProvider, both no-provider preconditions) /
    SIDE_QUESTION_FAILED, the hub forwards the code verbatim and maps REST
    statuses (404/400/413/422/409/500), the shell classifies by code. The
    answer reply after a hub timeout is one wasted model call, not a leak
    (comment at the reply site). Handler-level table test covers all six
    refusal branches.
    - fork-owned new files: `agent/session/sidequestion.go`,
      `agent/session/sidequestion_test.go`, `exts/4zsidequestion/`
      (namespace binding and its `extension_test.go`,
      `proto/types/4zsidequestion.proto` generated to
      `exts/4zsidequestion/4zsidequestion.pb.go`),
      `pkg/web/service/4zsidequestion.go` (forward + REST face:
      `POST /api/sessions/{sessionID}/side-question`), its test
      `pkg/web/service/4zsidequestion_test.go`; composition rows in
      `pkg/assembly/profile.go` (fork-owned).
    - hooks: `pkg/web/service/application_dispatch.go` (+3, cumulative 9),
      `pkg/web/service/agents_mux.go` (+3, cumulative 20),
      `pkg/web/hubapp/app.go` (+2).
    - Tests: `go test ./agent/session ./pkg/web/service ./exts/4zsidequestion -count=1`;
      `make check-fork STRICT=1` (run in the composed cm/int checkout with the
      sibling replace checkouts present: hooks ok, none over budget, none
      unregistered).
    - Rollback: drop the two dispatch/mux hook rows and the hubapp extension,
      delete the fork-owned files; the seam disappears without an upstream
      behavior change.


## Superseded patches

These commits were on `tianwu/fixes` and are intentionally **not** carried after
the 2026-11-09 rebase. Do not reintroduce them without new evidence.

- **`fix(bash): give foreground shells EOF on stdin`**,
  **`fix(bash): keep stdin only for wait>0 background sessions`**,
  **`fix(bash): preserve stdin ownership and interactive script input`**,
  and the matching `docs: note wait>0 stdin behavior` commit.
  Upstream `a06d054a` (#197) now fixes the same hang: `keepStdin` is set only
  for `wait > 0`, the interpreter closes the otherwise-unused pipe writer for
  foreground non-interactive commands, an explicit `BashExecOptions.Stdin`
  still wins, and `docs/user/tools.md` documents the EOF / `wait>0` /
  `tmux send-keys` contract. The upstream tests are
  `tools/terminal/interpreter_test.go`; verify with
  `go test ./tools/terminal`. The regression history is recorded in the fork commits.

- **gogo native file-argument resolution (part of #6)** — upstream 8f1e081a
  adds `normalizeArgs`/`isGogoFileFlag` in `tools/gogo/gogo.go`; the fork's
  `Command.ResolvePaths` + `gogoFileFlags` map (and its context workdir) are
  dropped, and the tests now exercise the upstream helper. The instance-name
  protection this fork needs lives in spray/scan through
  `PreserveFlagValues`, not in gogo.
- **curl dump-header parent creation (part of #3/#41)** — upstream owns
  `-D` writing with `resolvePath` + `os.OpenFile`, including the `--retry`
  append behavior; the fork's inline `MkdirAll` for that one path is dropped.
  Other curl outputs still use the fork-owned `createFile` helper.

## Tests

Use the regression tests listed with each patch. For provider routing and
configuration checks, the focused suites are:

```sh
go test ./agent/provider ./pkg/config
```

The 37 rule-library line adds these entries (run with `-race` for the
affected packages; the timings are from the 2026-12-01 runs):

```sh
go test -race ./exts/4zrules ./exts/4zrulescmd ./exts/4zrulesync
go test -race ./tools/scan/engine ./tools/spray ./tools/proton
go test -race ./tools/toolargs ./tools/zombie
```

- `exts/4zrules`: the brick's dictionary/fingerprint/POC/spray-family hot
  reload, the idle gate (`commandStarted`/`commandCompleted`), the hand-off
  record/retry, the 16 MiB and symlink guards, and the dictionary `.TXT`
  identity. The 20a run took about 494 s; a `-p 1 -race` rerun 513 s.
- `exts/4zrulescmd`: the `rules` command's `kinds/put/get/rm/status/preview`,
  the eight applied kinds, the four per-call refusals, and the
  `handoff_pending` verdict (about 95–125 s in the 20a runs).
- `exts/4zrulesync`: the node-side rule sync (push/query/pending, the
  `4zrcin.RulesSync` sidecar; about 89–126 s).
- `tools/scan/engine`: the hot fingerprint/POC/extract proofs (about 415 s);
  `tools/spray` and `tools/proton`: the instance-layer paths; `tools/toolargs`
  and `tools/zombie`: the name-flag preserve.

A full `go test ./...` has no known failing test on a clean clone
(2026-11-30, #52–#56). What a machine lacks now skips with its reason instead
of failing:

- `tools/arsenal`: the `TestE2E_*` install suite skips when
  `https://github.com/` does not answer a HEAD within five seconds (#56);
  `-short` skips it as before.
- `cmd/harness`: the OrderLab fixture skips without a Python interpreter
  (`python3` or `python`, #54); its build follows the machine's `GOPROXY`.
- `aop`: the interop test skips without the `web/frontend/cyber-ui` checkout
  (#55). Run that module as `cd aop && go test ./...`; the root module's
  `go test ./...` does not reach it.

Still an observation, not a registered failure: under a fully loaded machine
`exts/inbox`'s `TestActiveBacklogLargerThanMailbox` can exceed its deadline;
it passes alone and with its package.

Observed once, not reproduced (2026-12-01, the 20a report): a multi-package
`-p 2 -race` run reported a race in `tools/resources.Init`'s `yaml.Marshal`.
`go test -race -count=5 ./tools/resources/` then passed five times (170 s) on
the same checkout; the stack was an existing test path, not the 20a/16
changes. Recorded as an observation, not a registered failure; the follow-up
`-p 1 -race` run of `exts/4zrules` passed.

## Build and deploy

Final pins (`origin/integrate/37`, `d45a2834`; these are the engine's
`go.mod` replaces, and the 4zrcin shell mirrors them):

| Module | Replace target |
| --- | --- |
| `github.com/chainreactors/gogo/v2` | `github.com/c1ayooo/gogo/v2 v2.15.1-0.20261201010853-1d3236903308` |
| `github.com/chainreactors/spray` | `github.com/c1ayooo/spray v1.3.3-0.20261201010828-4643f0fa8078` |
| `github.com/chainreactors/zombie` | `github.com/c1ayooo/zombie v1.3.1-0.20261201010839-f693ef667653` |
| `github.com/chainreactors/sdk` | `github.com/c1ayooo/4zgears v0.3.4-0.20261201014217-d0f55ab35de7` |
| `github.com/chainreactors/sdk/gogo` | `github.com/c1ayooo/4zgears/gogo v0.0.0-20261201014217-d0f55ab35de7` |
| `github.com/chainreactors/sdk/spray` | `github.com/c1ayooo/4zgears/spray v0.0.0-20261201014217-d0f55ab35de7` |
| `github.com/chainreactors/sdk/zombie` | `github.com/c1ayooo/4zgears/zombie v0.0.0-20261201014217-d0f55ab35de7` |

`github.com/chainreactors/words` is a direct dependency at
`v0.0.0-20260520145736-270600e60fb4` (the `c1ayooo/words` replace at the same
version). One 4zgears commit (`d0f55ab35de7`) gives the four nested module
pseudo-versions above; a bump changes all of them together.

Use the [4zrcin build scripts](https://github.com/c1ayooo/4zrcin)
with the same fork checkout for the Hub and scan binaries. The scripts select
platform tags and build `cmd/cyber-harness` and `cmd/cyber-scan`. Pass the
directory of a review worktree explicitly when checking an upstream merge.

Record the fork commit with the build. Deployment and rollback
use [4zrcin's deployment guide](https://github.com/c1ayooo/4zrcin/blob/main/docs/deploy.md).

## Rule

Confirm whether a bug belongs to the caller, the protocol contract or the fork.
For each patch, record the cause, regression test and rollback notes in its commit.

Rules for every change to this fork, whoever makes it:

- **Upstream's existing files carry registered hooks only.** A hook is at
  most 20 added lines (tests, docs and golden files are left out of the
  count but still registered; `go.mod` and `go.sum` are accounted line by
  line). The logic lives in fork-owned files: `exts/4z*`, `pkg/assembly`,
  `aop/payloads`. Register each changed upstream file by exact path under
  "Local patches"; a whole upstream file moved into a fork-owned package is
  registered under "Upstream files moved into fork-owned packages". `make check-fork` prints the verdict table;
  `make check-fork STRICT=1` fails on an unregistered file or an over-budget
  hook. No upstream file is over budget today; `make check-fork STRICT=1`
  is what holds it there.
- **Add to the protocol, never change it.** New payloads go into new files
  or anypb sidecars; upstream messages stay as they are.
- **State travels through the extension.** Pass it with `Provide`/`Use` on
  the scope, keep it on the extension instance, and clear it when the
  extension closes.
- **Compose 4z behaviour in the product root.** Today only the scan command
  passes the 4z blocks, through its assembly in `pkg/assembly`; `cmd/agent`
  and `cmd/audit` compose none.
- **Before pushing, run the full `go test ./...`** and compare the result
  with the failures listed under "Tests": those predate the work, anything
  else is a regression. A change to fence admission also passes
  `scripts/acceptance/fence-parity.sh` in the 4zrcin checkout, every verdict
  identical to the baseline.
