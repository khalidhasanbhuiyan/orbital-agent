package brain

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// v7.17 generalized calculation: ANY arithmetic expression, not one
// example. Recursive-descent evaluator (+ - * / % ^, parentheses,
// unary, postfix %, sqrt(), factorial) over English/Bangla digits
// and word operators. Deterministic hands for every brain.

func normalizeCalcText(s string) string {
	r := strings.NewReplacer(
		"০", "0", "১", "1", "২", "2", "৩", "3", "৪", "4",
		"৫", "5", "৬", "6", "৭", "7", "৮", "8", "৯", "9",
		"×", "*", "÷", "/", "−", "-", "–", "-",
	)
	s = r.Replace(strings.ToLower(s))
	// percent-of first: "20% of 500" / "20 percent of 500"
	s = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*(?:%|percent|পারসেন্ট)\s+(?:of|er|এর)\s+`).ReplaceAllString(s, "($1/100)*")
	for _, p := range []struct{ a, b string }{
		{"multiplied by", "*"}, {"divided by", "/"}, {"square root of", "sqrt"},
		{"plus", "+"}, {"minus", "-"}, {"times", "*"}, {"modulo", "%"}, {"mod", "%"},
		{"যোগ", "+"}, {"বিয়োগ", "-"}, {"গুণ", "*"}, {"ভাগ", "/"},
		{"jog", "+"}, {"biyog", "-"}, {"gun", "*"}, {"bhag", "/"},
	} {
		s = strings.ReplaceAll(s, " "+p.a+" ", " "+p.b+" ")
		s = regexp.MustCompile(`\b`+regexp.QuoteMeta(p.a)+`\b`).ReplaceAllString(s, p.b)
	}
	return s
}

var calcCandidateRe = regexp.MustCompile(`(?:sqrt\s*)?\(?\s*-?\d[\d,]*(?:\.\d+)?(?:\s*(?:[+\-*/%^!()]|sqrt)\s*-?\d[\d,]*(?:\.\d+)?)*\s*\)?%?`)

// extractCalculation returns normalized expression + value.
func extractCalculation(text string) (string, float64, bool) {
	low := strings.ToLower(text)
	calcVerb := containsAny(low, "calculate", "calc", "compute", "solve", "hisab", "হিসাব", "কত হয়", "koto hoy", "calculator", "ক্যালকুলেটর", "what is", "কত")
	norm := normalizeCalcText(text)
	// Date guard: bare 2026-12-25 is not a calculation.
	if !calcVerb && regexp.MustCompile(`\b20\d\d-\d\d-\d\d\b`).MatchString(norm) {
		return "", 0, false
	}
	best := ""
	var bestVal float64
	// Longest parseable arithmetic substring (parens/factorial safe).
	allowed := func(r rune) bool {
		return r >= '0' && r <= '9' || strings.ContainsRune("+-*/%^!()., ", r)
	}
	runes := []rune(norm)
	for i := 0; i < len(runes); i++ {
		for j := i + 3; j <= len(runes); j++ {
			sub := string(runes[i:j])
			okChars := true
			for _, r := range sub {
				if !allowed(r) && !strings.HasPrefix(sub, "sqrt") {
					okChars = false
					break
				}
			}
			if !okChars {
				continue
			}
			cand := strings.TrimSpace(strings.ReplaceAll(sub, ",", ""))
			cand = strings.Trim(cand, " .")
			if !strings.ContainsAny(cand, "+-*/%^!") && !strings.Contains(cand, "sqrt") {
				continue
			}
			if v, ok := evalExpr(cand); ok && len(strings.ReplaceAll(cand, " ", "")) > len(strings.ReplaceAll(best, " ", "")) {
				best, bestVal = cand, v
			}
		}
	}
	if best == "" {
		return "", 0, false
	}
	// Bare expression or explicit calc intent only; a number inside
	// an unrelated sentence ("open chrome 2 times") must not hijack.
	trimmed := strings.TrimSpace(norm)
	bare := strings.Trim(trimmed, " ?.।=") == strings.ReplaceAll(best, " ", "") || len(strings.Fields(trimmed)) <= 3
	if !calcVerb && !bare {
		return "", 0, false
	}
	return strings.ReplaceAll(best, " ", ""), bestVal, true
}

type calcParser struct {
	s string
	i int
}

func evalExpr(s string) (float64, bool) {
	p := &calcParser{s: strings.ReplaceAll(s, " ", "")}
	v, ok := p.expr()
	if !ok || p.i != len(p.s) || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}
func (p *calcParser) peek() byte {
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}
func (p *calcParser) expr() (float64, bool) {
	v, ok := p.term()
	for ok && (p.peek() == '+' || p.peek() == '-') {
		op := p.s[p.i]
		p.i++
		r, ok2 := p.term()
		if !ok2 {
			return 0, false
		}
		if op == '+' {
			v += r
		} else {
			v -= r
		}
	}
	return v, ok
}
func (p *calcParser) term() (float64, bool) {
	v, ok := p.factor()
	for ok && (p.peek() == '*' || p.peek() == '/' || p.peek() == '%') {
		// postfix percent already consumed in primary when followed
		// by operator/end; here % is modulo only between operands.
		op := p.s[p.i]
		p.i++
		r, ok2 := p.factor()
		if !ok2 || ((op == '/' || op == '%') && r == 0) {
			return 0, false
		}
		switch op {
		case '*':
			v *= r
		case '/':
			v /= r
		case '%':
			v = math.Mod(v, r)
		}
	}
	return v, ok
}
func (p *calcParser) factor() (float64, bool) {
	v, ok := p.unary()
	if ok && p.peek() == '^' {
		p.i++
		r, ok2 := p.factor() // right-assoc
		if !ok2 {
			return 0, false
		}
		v = math.Pow(v, r)
	}
	return v, ok
}
func (p *calcParser) unary() (float64, bool) {
	if p.peek() == '-' {
		p.i++
		v, ok := p.unary()
		return -v, ok
	}
	if p.peek() == '+' {
		p.i++
		return p.unary()
	}
	return p.primary()
}
func (p *calcParser) primary() (float64, bool) {
	var v float64
	var ok bool
	if strings.HasPrefix(p.s[p.i:], "sqrt") {
		p.i += 4
		v, ok = p.primary()
		if !ok || v < 0 {
			return 0, false
		}
		v = math.Sqrt(v)
	} else if p.peek() == '(' {
		p.i++
		v, ok = p.expr()
		if !ok || p.peek() != ')' {
			return 0, false
		}
		p.i++
	} else {
		start := p.i
		for p.i < len(p.s) && (p.s[p.i] >= '0' && p.s[p.i] <= '9' || p.s[p.i] == '.') {
			p.i++
		}
		if start == p.i {
			return 0, false
		}
		var err error
		v, err = strconv.ParseFloat(p.s[start:p.i], 64)
		if err != nil {
			return 0, false
		}
		ok = true
	}
	// postfix % and !
	for p.peek() == '%' || p.peek() == '!' {
		// % followed by a digit/( is modulo, handled in term().
		if p.peek() == '%' && p.i+1 < len(p.s) && (p.s[p.i+1] >= '0' && p.s[p.i+1] <= '9' || p.s[p.i+1] == '(') {
			break
		}
		if p.peek() == '%' {
			v /= 100
		} else {
			if v < 0 || v > 170 || v != math.Trunc(v) {
				return 0, false
			}
			f := 1.0
			for n := 2.0; n <= v; n++ {
				f *= n
			}
			v = f
		}
		p.i++
	}
	return v, ok
}

func formatCalc(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// EvaluateCalculation: "expr = result" for any expression.
func EvaluateCalculation(text string) (string, bool) {
	expr, v, ok := extractCalculation(text)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%s = %s", expr, formatCalc(v)), true
}

// CalculationSteps: calculator named -> open + type expr= (action
// triggers); plain calculate -> reply step with verified result.
func CalculationSteps(text string) ([]PlanStep, string, bool) {
	low0 := strings.ToLower(text)
	if negatedActionCommand(text) || containsAny(low0, "don't", "do not", "করো না", "koro na", "korba na") {
		return nil, "", false
	}
	expr, v, ok := extractCalculation(text)
	if !ok {
		return nil, "", false
	}
	result := fmt.Sprintf("%s = %s", expr, formatCalc(v))
	low := strings.ToLower(text)
	if containsAny(low, "calculator", "ক্যালকুলেটর") {
		return []PlanStep{
			{Action: "open", Target: "calculator", Label: "Open calculator", LabelBN: "ক্যালকুলেটর খোলা", Status: "pending"},
			{Action: "type", Text: expr + "=", Label: "Calculate " + expr, LabelBN: expr + " হিসাব", Status: "pending"},
		}, result, true
	}
	return []PlanStep{{Action: "reply", Text: result + ".", Label: "Calculate " + expr, LabelBN: expr + " হিসাব", Status: "pending"}}, result, true
}
