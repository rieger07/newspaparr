package cluster

import (
	"regexp"
	"strings"
	"unicode"
)

const maxExtractedEntities = 25

var (
	wireDatelineParenRe = regexp.MustCompile(
		`^\s*[A-Z][A-Z.'’/\-]*(?:[ \t]+[A-Z][A-Z.'’/\-]*){0,4}` +
			`(?:,[ \t]+[A-Za-z][A-Za-z.'’\-]*(?:,[ \t]+[A-Za-z0-9.'’\-]+|[ \t]+[A-Za-z0-9.'’\-]+){0,3})?` +
			`[ \t]*\([A-Za-z][A-Za-z.'’\- ]{0,28}\)[ \t]*(?:[—–]|--|-|:)[ \t]*`,
	)
	wireDatelineDateRe = regexp.MustCompile(
		`^\s*[A-Z][A-Z.'’/\-]*(?:[ \t]+[A-Z][A-Z.'’/\-]*){0,4},[ \t]+` +
			`(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Sept|Oct|Nov|Dec|January|February|March|April|June|July|August|September|October|November|December)\.?` +
			`[ \t]+\d{1,2}(?:,[ \t]+\d{4})?[ \t]*(?:[—–]|--|-)[ \t]*`,
	)
	wireDatelineAgencyRe = regexp.MustCompile(
		`^\s*(?:\((?:AP|Reuters|AFP|UPI|Bloomberg|dpa|DPA|PA|CP|AAP|Kyodo|Xinhua|TASS|EFE|ANSA|Associated Press|The Associated Press)\)|(?:AP|Reuters|AFP|UPI))` +
			`(?:[ \t]*(?:[—–]|--)|[ \t]+-[ \t]+|:[ \t]+)`,
	)

	currencyRe = regexp.MustCompile(`([$€£¥])\s*(\d+(?:,\d{3})*(?:\.\d+)?)\s*(trillion|billion|million|thousand|[tbmTBM])?\b`)
	percentRe  = regexp.MustCompile(`\b(\d+(?:\.\d+)?)\s*(?:%|percent\b)`)
	yearRe     = regexp.MustCompile(`\b((?:19|20)\d{2})\b`)
	dottedAcro = regexp.MustCompile(`\b([A-Z](?:\.[A-Z]){1,5}\.?)`)
	numberRe   = regexp.MustCompile(`\b(\d+(?:,\d{3})*(?:\.\d+)?)\s*(trillion|billion|million|thousand)?\b`)
)

// newsStopwords is a curated lowercase English news stopword list.
var newsStopwords = map[string]struct{}{
	"a": {}, "about": {}, "above": {}, "according": {}, "across": {}, "afp": {},
	"after": {}, "again": {}, "against": {}, "all": {}, "along": {}, "also": {},
	"am": {}, "amid": {}, "among": {}, "an": {}, "and": {}, "another": {},
	"any": {}, "ap": {}, "are": {}, "around": {}, "as": {}, "ask": {},
	"asked": {}, "asks": {}, "at": {}, "audio": {}, "aug": {}, "august": {},
	"back": {}, "be": {}, "because": {}, "been": {}, "before": {}, "behind": {},
	"being": {}, "below": {}, "beneath": {}, "beside": {}, "between": {}, "beyond": {},
	"both": {}, "breaking": {}, "but": {}, "by": {}, "can": {}, "click": {},
	"could": {}, "dec": {}, "december": {}, "did": {}, "do": {}, "does": {},
	"doing": {}, "done": {}, "down": {}, "during": {}, "each": {}, "either": {},
	"even": {}, "except": {}, "feb": {}, "february": {}, "few": {}, "for": {},
	"fri": {}, "friday": {}, "from": {}, "get": {}, "gets": {}, "go": {},
	"goes": {}, "going": {}, "got": {}, "had": {}, "has": {}, "have": {},
	"having": {}, "he": {}, "her": {}, "here": {}, "hers": {}, "herself": {},
	"him": {}, "himself": {}, "his": {}, "how": {}, "however": {}, "in": {},
	"inside": {}, "into": {}, "is": {}, "it": {}, "its": {}, "itself": {},
	"jan": {}, "january": {}, "jul": {}, "july": {}, "jun": {}, "june": {},
	"just": {}, "like": {}, "live": {}, "made": {}, "make": {}, "makes": {},
	"many": {}, "mar": {}, "may": {}, "me": {}, "meanwhile": {}, "might": {},
	"mine": {}, "mon": {}, "monday": {}, "more": {}, "most": {}, "much": {},
	"must": {}, "my": {}, "myself": {}, "near": {}, "neither": {}, "news": {},
	"no": {}, "none": {}, "nor": {}, "not": {}, "nothing": {}, "nov": {},
	"november": {}, "now": {}, "oct": {}, "october": {}, "of": {}, "off": {},
	"on": {}, "one": {}, "only": {}, "onto": {}, "or": {}, "other": {},
	"others": {}, "our": {}, "ours": {}, "ourselves": {}, "out": {}, "over": {},
	"own": {}, "per": {}, "photo": {}, "photos": {}, "read": {}, "report": {},
	"reported": {}, "reporting": {}, "reports": {}, "reuters": {}, "said": {}, "same": {},
	"sat": {}, "saturday": {}, "say": {}, "saying": {}, "says": {}, "sep": {},
	"sept": {}, "september": {}, "several": {}, "shall": {}, "she": {}, "should": {},
	"since": {}, "so": {}, "some": {}, "source": {}, "still": {}, "subscribe": {},
	"such": {}, "sun": {}, "sunday": {}, "tell": {}, "tells": {}, "than": {},
	"that": {}, "the": {}, "their": {}, "theirs": {}, "them": {}, "themselves": {},
	"then": {}, "there": {}, "these": {}, "they": {}, "this": {}, "those": {},
	"through": {}, "throughout": {}, "thu": {}, "thursday": {}, "to": {}, "today": {},
	"told": {}, "tomorrow": {}, "too": {}, "toward": {}, "towards": {}, "tue": {},
	"tuesday": {}, "under": {}, "until": {}, "up": {}, "update": {}, "updated": {},
	"updates": {}, "upi": {}, "upon": {}, "very": {}, "via": {}, "video": {},
	"was": {}, "watch": {}, "we": {}, "wed": {}, "wednesday": {}, "well": {},
	"were": {}, "what": {}, "whatever": {}, "when": {}, "where": {}, "whereas": {},
	"whether": {}, "which": {}, "whichever": {}, "while": {}, "who": {}, "whom": {},
	"whose": {}, "why": {}, "will": {}, "with": {}, "within": {}, "without": {},
	"would": {}, "yesterday": {}, "yet": {}, "you": {}, "your": {}, "yours": {},
	"yourself": {}, "yourselves": {}, "apr": {}, "april": {},
}

var nonEntityAcronyms = map[string]struct{}{
	"AM": {}, "PM": {}, "ET": {}, "PT": {}, "CT": {}, "MT": {},
	"EST": {}, "EDT": {}, "PST": {}, "PDT": {}, "CST": {}, "CDT": {},
	"MST": {}, "MDT": {}, "GMT": {}, "UTC": {}, "AP": {}, "AFP": {},
	"UPI": {}, "DPA": {}, "LIVE": {}, "NEWS": {}, "READ": {}, "VIDEO": {},
	"AUDIO": {}, "PHOTO": {}, "PHOTOS": {}, "WATCH": {}, "UPDATE": {},
	"UPDATED": {}, "BREAK": {}, "BREAKING": {}, "OPINION": {}, "EDITOR": {},
}

var knownAbbreviations = map[string]struct{}{
	"mr": {}, "mrs": {}, "ms": {}, "dr": {}, "prof": {}, "sen": {},
	"rep": {}, "gov": {}, "pres": {}, "gen": {}, "col": {}, "lt": {},
	"st": {}, "inc": {}, "corp": {}, "co": {}, "ltd": {}, "jr": {},
	"sr": {}, "vs": {}, "etc": {}, "jan": {}, "feb": {}, "mar": {},
	"apr": {}, "jun": {}, "jul": {}, "aug": {}, "sep": {}, "sept": {},
	"oct": {}, "nov": {}, "dec": {},
}

// StripPublisherSuffix removes trailing aggregator attribution such as " - Reuters",
// " - AP News", or " | The New York Times" from headlines.
func StripPublisherSuffix(headline string) string {
	s := strings.TrimSpace(headline)
	if s == "" {
		return ""
	}
	bestIdx := -1
	bestSepLen := 0
	for _, sep := range []string{" - ", " | ", " — ", " – "} {
		if idx := strings.LastIndex(s, sep); idx > bestIdx {
			bestIdx = idx
			bestSepLen = len(sep)
		}
	}
	if bestIdx <= 0 {
		return s
	}
	prefix := strings.TrimSpace(s[:bestIdx])
	suffix := strings.TrimSpace(s[bestIdx+bestSepLen:])
	if len([]rune(prefix)) < 15 {
		return s
	}
	suffixRunes := len([]rune(suffix))
	wordCount := len(strings.Fields(suffix))
	if suffixRunes == 0 || suffixRunes > 40 || wordCount < 1 || wordCount > 5 {
		return s
	}
	if strings.ContainsAny(suffix, "?!") || strings.HasSuffix(suffix, ".") {
		return s
	}
	return prefix
}

// StripWireDateline removes leading wire-service dateline prefixes such as
// "WASHINGTON (AP) —" or "LONDON, Dec 18 (Reuters) -".
func StripWireDateline(text string) string {
	s := strings.TrimSpace(text)
	if s == "" {
		return ""
	}
	for _, re := range []*regexp.Regexp{wireDatelineParenRe, wireDatelineDateRe, wireDatelineAgencyRe} {
		if loc := re.FindStringIndex(s); loc != nil && loc[0] == 0 {
			return strings.TrimSpace(s[loc[1]:])
		}
	}
	return s
}

// NormalizeTokens returns deduplicated lowercase non-stopword tokens from text
// in first-appearance order.
func NormalizeTokens(text string) []string {
	ordered := tokenizeOrdered(StripWireDateline(text))
	if len(ordered) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ordered))
	out := make([]string, 0, len(ordered))
	for _, tok := range ordered {
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	return out
}

// tokenizeOrdered splits text into lowercase non-stopword tokens preserving order and duplicates.
func tokenizeOrdered(text string) []string {
	if text == "" {
		return nil
	}
	replacer := strings.NewReplacer("’", "'", "‘", "'", "“", " ", "”", " ")
	s := replacer.Replace(text)
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\''
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.Trim(part, "'")
		part = strings.TrimSuffix(part, "'s")
		part = strings.TrimSuffix(part, "'S")
		part = strings.ToLower(part)
		if part == "" {
			continue
		}
		// Split remaining internal apostrophes only if needed, otherwise drop apostrophe.
		if strings.ContainsRune(part, '\'') {
			part = strings.ReplaceAll(part, "'", "")
		}
		if len([]rune(part)) < 2 {
			continue
		}
		if isStopword(part) {
			continue
		}
		out = append(out, part)
	}
	return out
}

// ExtractEntities performs deterministic Zero-ML extraction of proper noun phrases,
// uppercase acronyms (2-6 chars), and normalized numbers/percentages/currencies/years.
// Returned entities are deduplicated, lowercase, and capped at 25 entries.
func ExtractEntities(headline, lead string) []string {
	seen := make(map[string]struct{}, maxExtractedEntities)
	out := make([]string, 0, maxExtractedEntities)
	add := func(ent string) {
		ent = strings.ToLower(strings.TrimSpace(ent))
		if ent == "" || len(out) >= maxExtractedEntities {
			return
		}
		if _, ok := seen[ent]; ok {
			return
		}
		seen[ent] = struct{}{}
		out = append(out, ent)
	}

	segments := []string{StripWireDateline(StripPublisherSuffix(headline)), StripWireDateline(lead)}
	for _, seg := range segments {
		if seg == "" || len(out) >= maxExtractedEntities {
			continue
		}
		extractProperNounsAndAcronyms(seg, add)
		extractNumericEntities(seg, add)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func extractProperNounsAndAcronyms(text string, add func(string)) {
	replacer := strings.NewReplacer("’", "'", "‘", "'", "“", "\"", "”", "\"")
	s := replacer.Replace(text)

	// Normalize dotted acronyms first (e.g. U.S. -> us, E.U. -> eu).
	for _, m := range dottedAcro.FindAllStringSubmatch(s, -1) {
		clean := strings.ReplaceAll(m[1], ".", "")
		if len(clean) >= 2 && len(clean) <= 6 {
			if _, skip := nonEntityAcronyms[clean]; !skip {
				add(clean)
			}
		}
	}

	// Replace dotted acronyms with placeholders removed so phrase detection stays clean.
	s = dottedAcro.ReplaceAllString(s, " ")

	words := strings.Fields(s)
	allCapsSegment := isMostlyAllCaps(words)

	phrase := make([]string, 0, 5)
	phraseHasNonInitial := false
	sentenceStart := true

	flushPhrase := func() {
		defer func() {
			phrase = phrase[:0]
			phraseHasNonInitial = false
		}()
		// Strip trailing "of" if somehow captured.
		for len(phrase) > 0 && strings.EqualFold(phrase[len(phrase)-1], "of") {
			phrase = phrase[:len(phrase)-1]
		}
		if len(phrase) >= 2 {
			add(strings.Join(phrase, " "))
		} else if len(phrase) == 1 && phraseHasNonInitial {
			w := strings.ToLower(phrase[0])
			if len([]rune(w)) >= 3 && !isStopword(w) {
				add(w)
			}
		}
	}

	for i, raw := range words {
		core, endPunct := splitWordAndPunct(raw)
		if core == "" {
			flushPhrase()
			if endsSentence(raw) {
				sentenceStart = true
			}
			continue
		}

		// Strip possessive suffix.
		core = strings.TrimSuffix(core, "'s")
		core = strings.TrimSuffix(core, "'S")
		core = strings.Trim(core, "'")
		if core == "" {
			flushPhrase()
			if endPunct != "" {
				sentenceStart = endsSentenceToken(core, endPunct)
			}
			continue
		}

		// Check uppercase acronym (2-6 chars, letters or letters+digits like G7).
		if !allCapsSegment && isUppercaseAcronym(core) {
			if _, skip := nonEntityAcronyms[core]; !skip {
				add(core)
			}
		}

		lower := strings.ToLower(core)
		capWord := isCapitalizedWord(core)
		isBreak := endPunct != "" && !isAbbreviation(lower, endPunct)

		if capWord {
			if sentenceStart && isStopword(lower) {
				// Skip sentence-initial stopwords such as "The" in "The Federal Reserve".
				sentenceStart = false
				if isBreak {
					flushPhrase()
					sentenceStart = endsSentenceToken(lower, endPunct)
				}
				continue
			}
			if isStopword(lower) && len(phrase) == 0 {
				sentenceStart = false
				if isBreak {
					sentenceStart = endsSentenceToken(lower, endPunct)
				}
				continue
			}
			// Do not merge across non-leading stopwords (helps avoid swallowing Title Case prepositions).
			if isStopword(lower) {
				flushPhrase()
				sentenceStart = false
				if isBreak {
					sentenceStart = endsSentenceToken(lower, endPunct)
				}
				continue
			}
			if len(phrase) < 5 {
				phrase = append(phrase, core)
				if !sentenceStart {
					phraseHasNonInitial = true
				}
			}
			sentenceStart = false
			if isBreak {
				flushPhrase()
				sentenceStart = endsSentenceToken(lower, endPunct)
			}
			continue
		}

		// Allow lowercase "of" strictly as an interior bridge inside proper noun phrases (e.g. "Bank of England").
		if lower == "of" && len(phrase) > 0 && !isBreak && i+1 < len(words) {
			nextCore, _ := splitWordAndPunct(words[i+1])
			if isCapitalizedWord(nextCore) {
				if len(phrase) < 5 {
					phrase = append(phrase, "of")
				}
				sentenceStart = false
				continue
			}
		}

		flushPhrase()
		sentenceStart = isBreak && endsSentenceToken(lower, endPunct)
	}
	flushPhrase()
}

func extractNumericEntities(text string, add func(string)) {
	for _, m := range currencyRe.FindAllStringSubmatch(text, -1) {
		symbol := m[1]
		num := strings.ReplaceAll(m[2], ",", "")
		unit := normalizeScale(m[3])
		add(symbol + num + unit)
	}
	masked := currencyRe.ReplaceAllString(text, " ")
	for _, m := range percentRe.FindAllStringSubmatch(masked, -1) {
		add(m[1] + "%")
	}
	masked = percentRe.ReplaceAllString(masked, " ")
	for _, m := range yearRe.FindAllStringSubmatch(masked, -1) {
		add(m[1])
	}
	for _, m := range numberRe.FindAllStringSubmatch(masked, -1) {
		rawNum := strings.ReplaceAll(m[1], ",", "")
		unit := normalizeScale(m[2])
		if unit != "" {
			add(rawNum + unit)
			continue
		}
		// Keep standalone numbers with >= 2 digits or decimals.
		if strings.ContainsRune(rawNum, '.') || len(rawNum) >= 2 {
			add(rawNum)
		}
	}
}

func normalizeScale(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "trillion", "t":
		return "t"
	case "billion", "b":
		return "b"
	case "million", "m":
		return "m"
	case "thousand", "k":
		return "k"
	default:
		return ""
	}
}

// Jaccard computes the Jaccard similarity |A ∩ B| / |A ∪ B| between two string slices.
func Jaccard(a, b []string) float64 {
	setA := toLowerSet(a)
	setB := toLowerSet(b)
	if len(setA) == 0 && len(setB) == 0 {
		return 0.0
	}
	inter := 0
	for k := range setA {
		if _, ok := setB[k]; ok {
			inter++
		}
	}
	union := len(setA) + len(setB) - inter
	if union == 0 {
		return 0.0
	}
	return float64(inter) / float64(union)
}

// TopQueryTokens selects up to maxTokens prioritized alphanumeric query terms
// suitable for SQLite FTS5 OR candidate retrieval.
func TopQueryTokens(headline, lead, slugTokens string, entities []string, maxTokens int) []string {
	if maxTokens <= 0 {
		maxTokens = 12
	}
	seen := make(map[string]struct{}, maxTokens)
	out := make([]string, 0, maxTokens)
	addTok := func(tok string) bool {
		if len(out) >= maxTokens {
			return false
		}
		tok = strings.ToLower(strings.TrimSpace(tok))
		if len([]rune(tok)) < 2 || isStopword(tok) {
			return true
		}
		if _, ok := seen[tok]; ok {
			return true
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
		return len(out) < maxTokens
	}

	// 1. Entity tokens first (most discriminative).
	for _, ent := range entities {
		parts := strings.FieldsFunc(ent, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		for _, p := range parts {
			if !addTok(p) {
				return out
			}
		}
	}
	// 2. Headline tokens.
	for _, tok := range NormalizeTokens(headline) {
		if !addTok(tok) {
			return out
		}
	}
	// 3. Slug tokens.
	for _, tok := range NormalizeTokens(slugTokens) {
		if !addTok(tok) {
			return out
		}
	}
	// 4. Lead tokens.
	for _, tok := range NormalizeTokens(lead) {
		if !addTok(tok) {
			return out
		}
	}
	return out
}

func overlapCount(a, b []string) int {
	setA := toLowerSet(a)
	setB := toLowerSet(b)
	if len(setA) == 0 || len(setB) == 0 {
		return 0
	}
	n := 0
	for k := range setA {
		if _, ok := setB[k]; ok {
			n++
		}
	}
	return n
}

func toLowerSet(items []string) map[string]struct{} {
	if len(items) == 0 {
		return nil
	}
	s := make(map[string]struct{}, len(items))
	for _, it := range items {
		k := strings.ToLower(strings.TrimSpace(it))
		if k == "" {
			continue
		}
		s[k] = struct{}{}
	}
	return s
}

func isStopword(tok string) bool {
	_, ok := newsStopwords[tok]
	return ok
}

func splitWordAndPunct(raw string) (core string, endPunct string) {
	trimmed := strings.TrimLeftFunc(raw, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	if trimmed == "" {
		return "", raw
	}
	runes := []rune(trimmed)
	end := len(runes)
	for end > 0 {
		r := runes[end-1]
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			break
		}
		end--
	}
	return string(runes[:end]), string(runes[end:])
}

func isCapitalizedWord(w string) bool {
	runes := []rune(w)
	if len(runes) == 0 || !unicode.IsUpper(runes[0]) {
		return false
	}
	hasAlpha := false
	for _, r := range runes {
		if unicode.IsLetter(r) {
			hasAlpha = true
		} else if r != '-' && r != '\'' && !unicode.IsDigit(r) {
			return false
		}
	}
	return hasAlpha
}

func isUppercaseAcronym(w string) bool {
	runes := []rune(w)
	if len(runes) < 2 || len(runes) > 6 {
		return false
	}
	hasUpper := false
	for _, r := range runes {
		if unicode.IsUpper(r) {
			hasUpper = true
			continue
		}
		if unicode.IsDigit(r) && hasUpper {
			continue
		}
		return false
	}
	return hasUpper
}

func isMostlyAllCaps(words []string) bool {
	alphaWords := 0
	upperWords := 0
	for _, raw := range words {
		core, _ := splitWordAndPunct(raw)
		if len([]rune(core)) < 2 {
			continue
		}
		hasLetter := false
		allUpper := true
		for _, r := range core {
			if unicode.IsLetter(r) {
				hasLetter = true
				if !unicode.IsUpper(r) {
					allUpper = false
				}
			}
		}
		if hasLetter {
			alphaWords++
			if allUpper {
				upperWords++
			}
		}
	}
	return alphaWords >= 4 && upperWords == alphaWords
}

func isAbbreviation(lowerWord, endPunct string) bool {
	if !strings.ContainsRune(endPunct, '.') {
		return false
	}
	_, ok := knownAbbreviations[lowerWord]
	return ok
}

func endsSentence(raw string) bool {
	return strings.ContainsAny(raw, ".!?;:")
}

func endsSentenceToken(lowerWord, endPunct string) bool {
	if isAbbreviation(lowerWord, endPunct) {
		return false
	}
	return strings.ContainsAny(endPunct, ".!?;:")
}
