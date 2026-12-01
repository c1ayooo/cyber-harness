# rules — instance rule library

`rules` is a pseudo-command of the bash tool, not a system binary. It reads and
extends the node's instance rule library (`<data>/rules`): the files the rule
hot-reload brick applies to the live scanners. A rule written here is used by
the next tool call that reads that kind; you do not restart the node.

## Verbs

```
rules kinds
rules put <kind> <name> [--file <path>]
rules get <kind> <name> [--builtin]
rules rm <kind> <name>
rules preview <kind> [--file <path>]
rules status
```

- `kinds` lists the kinds **this node actually applies** with their directory,
  file extensions and built-in counts. It is the authoritative list: do not
  assume a kind is supported because another scanner has it. Dictionary kinds
  also list their built-in names and line counts; for the large fingerprint and
  POC built-ins use `get --builtin <name>` once you know a name. The proton
  family prints as one kind naming its three routes; write those files with
  the route as the kind: `proton/keys`, `proton/spray` or `proton/spray-proton`.
- `put <kind> <name>` writes one generated rule. The content comes from
  `--file <path>` (relative paths are resolved against the session working
  directory) or from standard input when `--file` is omitted. It lands at
  `<kind>/gen/<name><ext>` (for a proton route,
  `proton/<route>/gen/<name>.yaml`) and is applied immediately when no scan is
  running. The name may use letters, digits, `.`, `_` and `-`. One file is at
  most 16 MiB.
- `get <kind> <name>` prints the text. By default an instance rule with that
  identity is preferred and the built-in of the same name is the fallback;
  `--builtin` reads only the built-in. Built-in text is offered for the
  fingerprint, POC, dictionary and spray-family kinds.
- `rm <kind> <name>` deletes a generated file. Only files under
  `<kind>/gen/` can be removed; operator files outside `gen/` are read-only
  for this command and are refused by name. Deleting a generated file that
  covered a built-in of the same identity puts the built-in back.
- `preview <kind>` counts what the text would expand to, without writing a
  file, an entry or any state. The content comes from `--file <path>` or
  standard input. `dicts` is the kind with a preview today. Three shapes are
  recognized, in this order:
  - a **mask** (the whole text, as `spray -w` reads it): the count is the
    expansion, e.g. `{?d#6}` is 1,000,000 entries and
    `/{?d#4}/index` is 10,000. Dictionary references (`{?0}`) need the
    scanner's `-d` flags, so preview refuses them; keywords (`@name`) use the
    node's loaded keyword table.
  - a **rule file** (one rule per line, as `spray -r` and the zombie rule
    files read them): the count is the number of rules. Each word of the
    dictionary you apply the file to becomes that many candidates.
  - a **word list**: any other text, counted as one word per non-empty line.
  The count is capped at 1,000,000. At or below the cap the exact count is
  printed (`preview: 1000000 entries`); above it the command prints only
  `preview: over 1000000 entries` and never materializes the expansion. Use it
  before `put` to avoid generating a dictionary that exhausts node memory.
- `status` prints the node's report: availability, pending state, built-in
  counts, the per-file state the node wrote, and any hand-off that did not
  complete (`handoff <engine>: <reason> (<time>)`). The state file always
  carries a `handoffs` map; when nothing is pending it is `{}` (the canonical
  empty shape), not an absent key.

## Kinds used per call, not kept in the library

Four kinds are deliberately not hot-loaded. The library refuses them by name
and the flag is the way to use the file for one call:

| Kind | Per-call usage |
| --- | --- |
| `zombie-rules`, `zombie-common` | `zombie --pwdrule/--userrule <file in the session work directory>` |
| `port` | `gogo --port-config <file>` |
| `workflows` | `gogo -w <workflow file>` or `gogo -W` |

`rules put`, `get` and `rm` on one of these names the replacement flag; the
file stays in your work directory and never enters the library.

## Ownership

- The command only creates `<kind>/gen/<name><ext>`. It never edits or deletes
  operator rules. `rm` addresses the same generated path only.
- A generated entry is shared by every project on this node: the rule
  directory is process-global. It stays until an operator deletes or promotes
  it; nothing expires automatically.
- The node is the judge. A file the scanner rejects is reported `failed` with
  the engine's reason; the previous version keeps running.
- The node applies changes only while no scan tool is in flight. A write that
  lands during a scan returns `pending`; the change is on disk and is applied
  before the next scan call.

## Source sidecar

When the session carries an identity (project, intent, run) the command writes
a sidecar next to the generated file:

```
<kind>/gen/<name><ext>.json
```

with the optional fields `project`, `intent`, `run`, `node` and `at` (UTC
RFC 3339). Missing fields are omitted, never invented. The brick copies the
sidecar into the state file's `generated_by`; the console shows it as the
entry's source. The sidecar is not a rule: the console does not list it, and
deleting the rule deletes it too.

## Verdicts

The command prints exactly one of:

- `applied: <path> (<kind>, N lines)` for a dictionary, or `N entries` for a fingerprint/POC file — the engines accepted it now. For `spray-common` the count is the number of keyword values: a file with one key and nine values reports nine lines, the same line semantics as a dictionary.
- `pending: <path> is on disk; a scan is running, it applies before the next scan call`
- `handoff pending: <path> — the rule is in the library, but gogo or zombie still runs the previous version; the node retries when it is idle`
- `failed: <engine reason>` — the file was rejected; the previous version (if
  any) keeps running.

`rm` prints `applied: removed <path>` and says when a built-in of the same name
is back.

# words mask and rule DSL

Both the dictionary files and the spray/zombie rule files use the `words`
library's generators. The reference below is transcribed from the
[chainreactors wiki](https://github.com/chainreactors/wiki) snapshot `cd0d867`
(`libs/words/index.md` and its two hashcat rule tables; the wiki credits
hashcat's rule-based attack). `words` is a Go rewrite of hashcat's mask/rule
generators: it implements the whole rule set except `M` (Memorize) and drops
hashcat's 5-rule / 10-character limits.

## Mask syntax

A mask is wrapped in `{...}`. The first character inside is `?` (plain
cartesian product) or `$` (greedy: N, then N-1, … characters). `#N` after a
character set repeats it N times.

```
{?l#3}       all three-letter lowercase combinations (26^3)
{$l#3}       3-letter, 2-letter and 1-letter lowercase combinations
{?ud#3}      uppercase + digits, three positions
{?0u#2}      every word of the first -d dictionary plus every uppercase letter,
             twice (dictionary index is 0-based)
{?01}        every word of dictionaries 0 and 1
{?d|\l|\d#2} the digits plus the literal letters l and d, two positions
{?u|@year}   uppercase letters plus the keyword table's years
```

Character sets (concatenating several means their union):

| Set | Characters |
| --- | --- |
| `l` | 26 lowercase letters |
| `u` | 26 uppercase letters |
| `w` | 52 letters, both cases |
| `d` | digits 0-9 |
| `h` | lowercase hex 0-9 a-f |
| `H` | uppercase hex 0-9 A-F |
| `x` | hex, both cases |
| `p` | punctuation `!"#$%&'()*+,-./:;<=>?@[\]^_`{|}~` |
| `P` | printable ASCII |
| `s` | whitespace `\t\n\r\v\f` |

`|` separates fields, `\` escapes a literal. `@name` references a keyword from
the rules repository's `zombie/keywords.yaml` (for example `@year`); the wiki
does not publish that file's format. Every `-d` dictionary (built-in or
custom) is registered under its 0-based index for `{?N}` references.

Examples:

```
spray -u http://target.example -w '/{?l#3}/{?ud#3}'
spray -u http://target.example -w '/aaa/bbb{?l#4}/ccc'
spray -w '{?0}.example.com' -d 1.txt
```

## Rule syntax

A rule file is one rule per line. A generation rule transforms every word; a
filter rule rejects words. `spray -r rule.txt -d words.txt` produces
`word count × rule count` candidates. With a rule file, `--rule-filter ">15"`
(or `--filter-rule`) keeps only candidates that pass the filter rule.

Generation rules (transcribed from the wiki's hashcat table; `N` is a
position, `X` a character):

| Name | Function | Description | Example |
| --- | --- | --- | --- |
| Nothing | `:` | do nothing | `:` |
| Lowercase | `l` | lowercase all letters | `l` |
| Uppercase | `u` | uppercase all letters | `u` |
| Capitalize | `c` | capitalize first letter, lowercase the rest | `c` |
| Invert Capitalize | `C` | lowercase first letter, uppercase the rest | `C` |
| Toggle Case | `t` | toggle every character's case | `t` |
| Toggle @ | `TN` | toggle the case at position N | `T3` |
| Reverse | `r` | reverse the word | `r` |
| Duplicate | `d` | duplicate the whole word | `d` |
| Duplicate N | `pN` | append the word N times | `p2` |
| Reflect | `f` | duplicate the word reversed | `f` |
| Rotate Left | `{` | rotate left | `{` |
| Rotate Right | `}` | rotate right | `}` |
| Append Character | `$X` | append X | `$1$2` |
| Prepend Character | `^X` | prepend X | `^1^2` |
| Truncate left | `[` | delete first character | `[` |
| Truncate right | `]` | delete last character | `]` |
| Delete @N | `DN` | delete the character at position N | `D3` |
| Extract range | `xNM` | keep M characters starting at N | `x04` |
| Omit range | `ONM` | delete M characters starting at N | `O12` |
| Insert @N | `iNX` | insert X at position N | `i4!` |
| Overwrite @N | `oNX` | overwrite position N with X | `o3$` |
| Truncate @ N | `'N` | truncate at position N | `'6` |
| Replace | `sXY` | replace every X with Y | `ss$` |
| Purge | `@X` | remove every X | `@s` |
| Duplicate first N | `zN` | repeat the first character N times | `z2` |
| Duplicate last N | `ZN` | repeat the last character N times | `Z2` |
| Duplicate all | `q` | duplicate every character | `q` |

Filter rules:

| Name | Function | Description | Example |
| --- | --- | --- | --- |
| Reject less | `<N` | reject words longer than N | `<G` |
| Reject greater | `>N` | reject words shorter than N | `>8` |
| Reject equal | `_N` | reject words whose length is not N | `_7` |
| Reject contain | `!X` | reject words containing X | `!z` |
| Reject not contain | `/X` | reject words not containing X | `/e` |
| Reject equal first | `(X` | reject words not starting with X | `(h` |
| Reject equal last | `)X` | reject words not ending with X | `)t` |
| Reject equal at | `=NX` | reject words without X at position N | `=1a` |
| Reject contains | `%NX` | reject words with fewer than N copies of X | `%2a` |
| Reject contains | `Q` | reject words matching the saved memory (palindrome check with `rMrQ`) | `rMrQ` |

The wiki notes that its `<N` / `>N` descriptions are copied verbatim from
hashcat's table and read inverted; treat the function column as the reference.
`M` (Memorize) is the one hashcat rule not implemented.
