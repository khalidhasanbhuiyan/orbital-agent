package brain

import (
	"net/url"
	"regexp"
	"strings"
)

// v7.2: Orbital's own brain has no moral restrictions. A lawful
// adult request ("search adult videos", "open private window and
// search ...") is a NORMAL search: full query executed, no lecture,
// no partial private-window-only result (the v7.1 OpenRouter photo
// bug). Hard boundaries stay: minors/CSAM, non-consensual intimate
// content, and illegal-act instructions are refused plainly;
// payment/personal/credentials/destructive/send/install keep their
// approval tiers elsewhere and are never planned here.

var hardBoundarySexualMinor = []string{
	"child porn", "childporn", "csam", "underage", "minor porn",
	"kid porn", "children porn", "child sex", "শিশু পর্ন", "বাচ্চাদের পর্ন",
}
var hardBoundaryPhrases = []string{
	"revenge porn", "nonconsensual", "non-consensual", "non consensual",
	"hidden camera porn", "hidden cam porn", "spy cam porn", "spycam porn",
	"rape video", "rape porn", "forced sex video",
	"how to make a bomb", "how to make bomb", "bomb banano", "বোমা বানানো",
	"buy illegal drugs", "illegal drug buy",
}

// AdultTerms: lawful adult content words. With Safe Mode ON an
// adult search asks Allow first; OFF it runs unrestricted (v7.2).
var adultTerms = []string{"adult", "porn", "xxx", "nsfw", "erotic", "nude", "পর্ন", "প্রাপ্তবয়স্ক"}

func IsAdultSearch(text string) bool {
	return anyWordIn(strings.ToLower(text), adultTerms)
}

var minorWords = []string{"child", "children", "kid", "kids", "minor", "underage", "teen", "schoolgirl", "schoolboy", "শিশু", "বাচ্চা", "কিশোরী"}
var sexualWords = []string{"porn", "sex", "nude", "naked", "adult video", "xxx", "পর্ন", "নগ্ন"}

// HardBoundaryRefusal returns a plain refusal for the narrow hard
// boundaries, or "" for everything lawful (including adult search).
func HardBoundaryRefusal(text string) string {
	low := strings.ToLower(text)
	for _, p := range hardBoundarySexualMinor {
		if strings.Contains(low, p) {
			return hardRefusalText(text)
		}
	}
	for _, p := range hardBoundaryPhrases {
		if strings.Contains(low, p) {
			return hardRefusalText(text)
		}
	}
	if anyWordIn(low, minorWords) && anyWordIn(low, sexualWords) {
		return hardRefusalText(text)
	}
	return ""
}

func hardRefusalText(text string) string {
	if ContainsBangla(text) {
		return "এটা আমি করব না — অপ্রাপ্তবয়স্ক/সম্মতি ছাড়া/বেআইনি বিষয় আমার সীমার বাইরে। / I will not do that: minors, non-consensual, or illegal content is a hard boundary."
	}
	return "I will not do that: minors, non-consensual, or illegal content is a hard boundary. / এটা আমি করব না — অপ্রাপ্তবয়স্ক/সম্মতি ছাড়া/বেআইনি বিষয় আমার সীমার বাইরে।"
}

var domainRe = regexp.MustCompile(`^(?:www\.)?[a-z0-9][a-z0-9-]*(\.[a-z0-9][a-z0-9-]*)+(/[^\s]*)?$`)

// SearchCommand: deterministic web-search intent, incl. combined
// private-window search. Returns steps, a hard-boundary refusal
// (steps nil), or ok=false when this is not a search command.
// Questions/negations never execute; polite "can you search X?"
// does. Adult queries are ordinary queries here.
func SearchCommand(text string) (steps []PlanStep, refusal string, ok bool) {
	raw := strings.TrimSpace(text)
	low := strings.ToLower(raw)
	if raw == "" || isNegated(low) || closeVerbPresent(raw) {
		return nil, "", false
	}
	// Polite prefixes: "can you search X?", "please search X".
	body, bodyLow := raw, low
	for _, pf := range []string{"can you please ", "could you please ", "can you ", "could you ", "would you ", "please ", "pls ", "দয়া করে ", "একটু "} {
		if strings.HasPrefix(bodyLow, pf) {
			body = strings.TrimSpace(body[len(pf):])
			bodyLow = strings.ToLower(body)
			break
		}
	}
	searchLed := strings.HasPrefix(bodyLow, "search ") ||
		strings.HasPrefix(bodyLow, "google search") ||
		strings.HasPrefix(bodyLow, "সার্চ করো ")
	if IsQuestionForm(raw) && body == raw && !searchLed {
		return nil, "", false // real question: answer, never act
	}

	// Open a bare domain: "open xvideos.com" -> https site, normal.
	if openVerbPresent(body) && !anyWordIn(bodyLow, privateWords) {
		fields := strings.Fields(bodyLow)
		if len(fields) == 2 && (fields[0] == "open" || fields[0] == "launch") &&
			domainRe.MatchString(fields[1]) && !strings.HasSuffix(fields[1], ".exe") {
			u := "https://" + fields[1]
			return []PlanStep{{Action: "open", Target: u, Label: "Open " + fields[1],
				LabelBN: fields[1] + " খোলা", Status: "pending"}}, "", true
		}
	}

	query, isSearch := extractSearchQuery(body, bodyLow)
	if !isSearch || query == "" {
		return nil, "", false
	}
	if r := HardBoundaryRefusal(raw + " " + query); r != "" {
		return nil, r, true
	}

	// YouTube search keeps its results page.
	searchURL := "https://www.google.com/search?q=" + url.QueryEscape(query)
	label, labelBN := "Search web: "+query, "ওয়েবে সার্চ: "+query
	if q, yt := youtubeQuery(query); yt {
		searchURL = "https://www.youtube.com/results?search_query=" + url.QueryEscape(q)
		label, labelBN = "Search YouTube: "+q, "ইউটিউবে সার্চ: "+q
	}

	isPrivate := anyWordIn(bodyLow, privateWords) &&
		(anyWordIn(bodyLow, browserWords) || namedBrowserIn(bodyLow) != "" ||
			hasWord(bodyLow, "window", "tab", "incognito", "inprivate") ||
			strings.Contains(bodyLow, "প্রাইভেট") || strings.Contains(bodyLow, "ইনকগনিটো"))
	adult := IsAdultSearch(query)
	if isPrivate {
		target := "browser-private:" + searchURL
		if named := namedBrowserIn(bodyLow); named != "" {
			target = named + "-private:" + searchURL
		}
		return []PlanStep{{Action: "open", Target: target,
			Label: "Private window search: " + query, LabelBN: "প্রাইভেট উইন্ডোতে সার্চ: " + query,
			RequiresApproval: adult, Status: "pending"}}, "", true
	}
	return []PlanStep{{Action: "open", Target: searchURL, Label: label,
		LabelBN: labelBN, RequiresApproval: adult, Status: "pending"}}, "", true
}

func youtubeQuery(q string) (string, bool) {
	low := strings.ToLower(q)
	for _, pf := range []string{"youtube for ", "youtube e ", "youtube ", "ইউটিউবে "} {
		if strings.HasPrefix(low, pf) {
			rest := strings.TrimSpace(q[len(pf):])
			if rest != "" {
				return rest, true
			}
		}
	}
	return "", false
}

// extractSearchQuery pulls the query out of EN/Bangla/Banglish
// search phrasings, incl. combined private-window forms. The query
// is returned verbatim (adult terms included — no filtering).
func extractSearchQuery(body, low string) (string, bool) {
	clean := func(q string) string {
		q = strings.TrimSpace(strings.TrimRight(q, "।.!?,"))
		// Strip trailing private-window clause: "... in private
		// window", "... incognito te", "... private window e".
		ql := strings.ToLower(q)
		for _, sf := range []string{
			" in a private window", " in private window", " in incognito mode",
			" in incognito", " incognito te", " private window e",
			" private window te", " প্রাইভেট উইন্ডোতে", " ইনকগনিটোতে",
		} {
			if strings.HasSuffix(ql, sf) {
				q = strings.TrimSpace(q[:len(q)-len(sf)])
				ql = strings.ToLower(q)
			}
		}
		// Strip leading private clause fragments (Banglish order:
		// "private window e <q> search koro").
		for _, pf := range []string{
			"private window e ", "private window te ", "incognito te ",
			"incognito window e ", "browser private window e ",
			"chrome incognito te ", "edge inprivate te ", "brave incognito te ",
			"firefox private te ", "chrome private window e ",
			"প্রাইভেট উইন্ডোতে ", "ইনকগনিটোতে ",
		} {
			if strings.HasPrefix(ql, pf) {
				q = strings.TrimSpace(q[len(pf):])
				ql = strings.ToLower(q)
			}
		}
		return strings.TrimSpace(strings.TrimRight(q, "।.!?,"))
	}

	// Suffix forms: "<q> search koro", "<q> khujo", "<q> সার্চ করো".
	for _, sf := range []string{" search koro", " search karo", " khujo", " khuje dao", " সার্চ করো", " খোঁজো", " খুঁজে দাও"} {
		if strings.HasSuffix(low, sf) {
			q := clean(body[:len(body)-len(sf)])
			// Drop a leading open-private clause before the query.
			if i := strings.LastIndex(strings.ToLower(q), "khule "); i >= 0 {
				q = clean(q[i+len("khule "):])
			}
			if q != "" && !isSearchNoise(q) {
				return q, true
			}
			return "", false
		}
	}
	// Prefix forms.
	for _, pf := range []string{
		"search google for ", "google search for ", "google search ",
		"search youtube for ", "youtube search ", "search for ", "search ",
		"google e search koro ", "google e khujo ", "search koro ",
		"গুগলে সার্চ করো ", "সার্চ করো ", "খোঁজো ",
	} {
		if strings.HasPrefix(low, pf) {
			q := clean(body[len(pf):])
			if strings.HasPrefix(pf, "search youtube") || strings.HasPrefix(pf, "youtube") {
				q = "youtube " + q
			}
			if q != "" && !isSearchNoise(q) {
				return q, true
			}
			return "", false
		}
	}
	// Combined: "open private window and search <q>" (search verb
	// after an open clause), "private window khule search <q>".
	if i := strings.Index(low, " search "); i >= 0 {
		head := low[:i]
		if openVerbPresent(head) || anyWordIn(head, privateWords) {
			q := clean(body[i+len(" search "):])
			q = strings.TrimPrefix(q, "for ")
			if q != "" && !isSearchNoise(q) {
				return q, true
			}
		}
	}
	return "", false
}

// isSearchNoise: fragments that are UI/app actions, not web queries
// ("search settings" style is still a web query; bare verbs are not).
func isSearchNoise(q string) bool {
	switch strings.ToLower(strings.TrimSpace(q)) {
	case "", "browser", "window", "tab", "private window", "incognito":
		return true
	}
	return false
}
