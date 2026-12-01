package rulescmd

import (
	"fmt"
	"io"
	"strings"

	coretool "github.com/chainreactors/cyber/core/tool"
	"github.com/chainreactors/words/mask"
	"github.com/chainreactors/words/rule"
)

// previewLimit caps a preview count (37 号 D7). Above it the command reports
// only that the input is over the limit; it never materializes the expansion.
const previewLimit int64 = 1_000_000

// previewKinds are the kinds whose text has a DSL that preview expands. Only
// dicts is wired today; under it the text is classified by content (mask,
// rule file or word list). The applied-kind list still comes from the runtime.
var previewKinds = map[string]bool{
	"dicts": true,
}

// previewResult is one count and the unit it is reported in.
type previewResult struct {
	count int64
	over  bool
	unit  string
}

// preview expands a mask, a rule file or a word list without writing anything:
// no file, no library entry, no state. The count is the number of entries the
// content would produce when used the way the scanners use it.
func (e *Extension) preview(execution *coretool.Execution, args []string, out io.Writer) (any, error) {
	positional, opts, err := parseArgs(args)
	if err != nil {
		return nil, err
	}
	if opts.builtin {
		return nil, fmt.Errorf("preview does not take --builtin")
	}
	if err := requireCount(positional, 1, "preview <kind>"); err != nil {
		return nil, err
	}
	kind := positional[0]
	if !previewKinds[kind] {
		return nil, fmt.Errorf("preview supports dicts, not %q", kind)
	}
	content, err := readContent(execution, opts.file, "preview")
	if err != nil {
		return nil, err
	}
	result, err := previewContent(string(content))
	if err != nil {
		return nil, err
	}
	if result.over {
		fmt.Fprintf(out, "preview: over %d %s\n", previewLimit, result.unit)
	} else {
		fmt.Fprintf(out, "preview: %d %s\n", result.count, result.unit)
	}
	return nil, nil
}

// previewContent classifies the text the way the scanners read it: a words mask
// (spray -w), a rule file (spray -r and the zombie rule files), or a plain word
// list. A mask wins when the text parses as one; a rule file wins over a word
// list when every non-empty line is a rule expression.
func previewContent(text string) (previewResult, error) {
	if strings.TrimSpace(text) == "" {
		return previewResult{}, fmt.Errorf("preview needs a mask, a rule file or a word list")
	}
	if result, ok, err := previewMask(text); ok || err != nil {
		return result, err
	}
	if result, ok := previewRules(text); ok {
		return result, nil
	}
	return previewWords(text), nil
}

// previewMask counts a mask program. It parses with the words lexer and parser
// but does not call mask.Eval: Eval starts the generator goroutines and would
// materialize the expansion. The factor for one mask is the generator's own
// formula (n^repeat, or the sum of n^1..n^repeat for the greedy form), saturated
// one past the limit.
func previewMask(text string) (previewResult, bool, error) {
	if !strings.ContainsAny(text, "{}") {
		return previewResult{}, false, nil
	}
	// The words lexer's readMask has no EOF exit: an unclosed mask spins
	// forever. Refuse the text before the lexer sees it.
	if !maskBracesBalanced(text) {
		return previewResult{}, true, fmt.Errorf("the mask is not closed: every { needs a matching } before the end of the input")
	}
	// A bare digit inside a character set is a dictionary index ({?0},
	// {?d|0}); the words lexer would print "index N out of dicts" and count
	// the mask as if the index contributed nothing. Preview has no -d context,
	// so reject it before the parser runs.
	if maskDictionaryIndex(text) {
		return previewResult{}, true, fmt.Errorf("the mask references a dictionary ({?N}); preview has no -d context")
	}
	parser := mask.NewParser(mask.NewLexer(text), nil, nil)
	program := parser.ParseProgram()
	if len(parser.Errors()) != 0 {
		return previewResult{}, true, fmt.Errorf("the mask does not parse: %s", parser.Errors()[0])
	}
	count := int64(1)
	masks := 0
	for _, expression := range program.Expressions {
		switch expression := expression.(type) {
		case *mask.Identifier:
			// Literal text contributes one factor.
		case *mask.MaskExpression:
			masks++
			size := int64(len(expression.CharacterSet))
			if size == 0 {
				return previewResult{}, true, fmt.Errorf("the mask %s has no character set (an unknown keyword or a dictionary reference)", expression.String())
			}
			factor := int64(0)
			if expression.Repeat >= 1 {
				if expression.Start.Literal == "?" {
					factor = satPow(size, expression.Repeat)
				} else {
					factor = satSumPowers(size, expression.Repeat)
				}
			}
			count = satMul(count, factor)
		default:
			// A number or any other node means this is not a mask program.
			return previewResult{}, true, fmt.Errorf("the mask program has an unsupported expression")
		}
	}
	if masks == 0 {
		// Braces that are not a mask are literal text (a dictionary line may
		// contain {word}); fall through to the rule/word classification.
		return previewResult{}, false, nil
	}
	return previewResult{count: count, over: count > previewLimit, unit: "entries"}, true, nil
}

// maskBracesBalanced reports whether every unescaped { has a matching } before
// the end of the input. A backslash escapes the next byte, the same way the
// words mask lexer treats it.
func maskBracesBalanced(text string) bool {
	open := false
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '{':
			if open {
				return false
			}
			open = true
		case '}':
			if !open {
				return false
			}
			open = false
		}
	}
	return !open
}

// maskDictionaryIndex reports whether a mask's character set uses a bare
// digit, which the words lexer reads as a dictionary index. The repeat count
// after the first unescaped '#' is not part of the character set, and an
// escaped digit is a literal.
func maskDictionaryIndex(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' {
			i++
			continue
		}
		if text[i] != '{' {
			continue
		}
		start := i + 1
		end := start
		for ; end < len(text); end++ {
			if text[end] == '\\' {
				end++
				continue
			}
			if text[end] == '}' {
				break
			}
		}
		body := text[start:end]
		for j := 0; j < len(body); j++ {
			if body[j] == '\\' {
				j++
				continue
			}
			if body[j] == '#' {
				body = body[:j]
				break
			}
		}
		for j := 0; j < len(body); j++ {
			if body[j] == '\\' {
				j++
				continue
			}
			if body[j] >= '0' && body[j] <= '9' {
				return true
			}
		}
		i = end
	}
	return false
}

// previewRules counts a rule file. A rule file is one rule per line; every word
// of the dictionary the rule is applied to becomes that many candidates. The
// count is the number of rule expressions, not their output.
func previewRules(text string) (previewResult, bool) {
	count := int64(0)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !isRuleLine(line) {
			return previewResult{}, false
		}
		count++
		if count > previewLimit {
			return previewResult{over: true, unit: "rules"}, true
		}
	}
	if count == 0 {
		return previewResult{}, false
	}
	return previewResult{count: count, unit: "rules"}, true
}

// isRuleLine reports whether the line is one words rule expression: every
// function token must be one the lexer recognized. Operands are not checked;
// the scanners judge a malformed rule when it runs.
func isRuleLine(line string) bool {
	program := rule.Compile(line, "")
	if len(program.Expressions) != 1 {
		return false
	}
	expression, ok := program.Expressions[0].(*rule.RuleExpression)
	if !ok {
		return false
	}
	functions := expression.Functions
	// The parser appends an empty function at the line end; drop the empties
	// there, but an empty function in the middle is an unrecognized character.
	for len(functions) > 0 && functions[len(functions)-1].FunctionToken.Type == rule.TOKEN_NULL {
		functions = functions[:len(functions)-1]
	}
	if len(functions) == 0 {
		return false
	}
	for _, function := range functions {
		if function.FunctionToken.Type == rule.TOKEN_NULL {
			return false
		}
	}
	return true
}

// previewWords counts a plain word list: one word per non-empty line.
func previewWords(text string) previewResult {
	count := int64(0)
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		count++
		if count > previewLimit {
			return previewResult{over: true, unit: "lines"}
		}
	}
	return previewResult{count: count, unit: "lines"}
}

// satMul multiplies with saturation one past the preview limit.
func satMul(a, b int64) int64 {
	if a == 0 || b == 0 {
		return 0
	}
	if a > previewLimit/b {
		return previewLimit + 1
	}
	return a * b
}

// satPow computes base^exponent with saturation. 2^20 is already past the
// limit, so a larger exponent cannot produce a countable value.
func satPow(base int64, exponent int) int64 {
	if exponent < 1 || base == 0 {
		return 0
	}
	if base == 1 {
		return 1
	}
	if exponent > 20 {
		return previewLimit + 1
	}
	result := int64(1)
	for i := 0; i < exponent; i++ {
		result = satMul(result, base)
		if result > previewLimit {
			return previewLimit + 1
		}
	}
	return result
}

// satSumPowers computes base^1 + ... + base^exponent (the greedy mask form)
// with saturation.
func satSumPowers(base int64, exponent int) int64 {
	if exponent < 1 || base == 0 {
		return 0
	}
	if base == 1 {
		return int64(exponent)
	}
	if exponent > 21 {
		return previewLimit + 1
	}
	sum := int64(0)
	power := int64(1)
	for i := 0; i < exponent; i++ {
		power = satMul(power, base)
		if power > previewLimit {
			return previewLimit + 1
		}
		sum += power
		if sum > previewLimit {
			return previewLimit + 1
		}
	}
	return sum
}
