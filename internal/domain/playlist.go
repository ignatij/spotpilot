package domain

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// MaxPlaylistBatchSize is the maximum number of track URIs accepted by the
// Spotify Web API per playlist-add request.
const MaxPlaylistBatchSize = 100

// Confidence thresholds for categorizing resolved tracks.
const (
	MatchConfidenceThreshold     = 0.85
	AmbiguousConfidenceThreshold = 0.50
	MaxAmbiguousAlternatives     = 3
)

// Playlist represents a Spotify playlist created or managed by spotpilot.
type Playlist struct {
	ID          string
	Name        string
	Description string
	Public      bool
	URI         string
	URL         string
}

// TrackQuery represents a single parsed track entry from a plain-text list.
// When TrackURI is populated (e.g. from a spotify:track:<id> line or URL),
// resolution skips search and uses that URI directly.
type TrackQuery struct {
	RawLine   string
	Artist    string
	Title     string
	AlbumHint string
	TrackURI  string
}

// ParseResult contains the parsed, deduplicated track queries and stats.
type ParseResult struct {
	Queries           []TrackQuery
	InputLines        int
	DuplicatesRemoved int
}

// ResolutionStatus classifies how confidently a TrackQuery matched Spotify.
type ResolutionStatus string

const (
	ResolutionMatched   ResolutionStatus = "matched"
	ResolutionAmbiguous ResolutionStatus = "ambiguous"
	ResolutionUnmatched ResolutionStatus = "unmatched"
)

// ScoredTrack pairs a candidate Spotify track with its similarity score [0, 1].
type ScoredTrack struct {
	Track Track
	Score float64
}

// TrackResolution holds the resolution outcome for one parsed TrackQuery.
type TrackResolution struct {
	Query        TrackQuery
	Status       ResolutionStatus
	Match        *ScoredTrack
	Alternatives []ScoredTrack
	UsedFallback bool
}

var (
	reNumberedPrefix       = regexp.MustCompile(`^\s*(?:#?\d+[.)]\s+|#\d+\s+)`)
	reBulletPrefix         = regexp.MustCompile(`^\s*[-*•–—+]\s+`)
	reSpotifyTrackID       = regexp.MustCompile(`^(?:spotify:track:|https?://open\.spotify\.com/(?:intl-[a-z]{2}/)?track/)([A-Za-z0-9]+)(?:\?.*)?$`)
	reExplicitAlbum        = regexp.MustCompile(`(?i)\s*[\(\[]\s*album\s*:\s*([^\)\]]+)\s*[\)\]]\s*`)
	reTrailingBrack        = regexp.MustCompile(`\s*\[([^\]]+)\]\s*$`)
	reParensOrBrack        = regexp.MustCompile(`\s*[\(\[][^\)\]]*[\)\]]`)
	reDashEdition          = regexp.MustCompile(`(?i)\s+[-–—]\s+(?:\d{4}\s+)?(?:remaster(?:ed)?|acoustic|live|radio\s+edit|single\s+version|album\s+version|deluxe|bonus\s+track|mono|stereo|instrumental|demo|explicit|clean|edit|remix|version|anniversary|reissue|original\s+mix).*$`)
	reTrailingEditionWords = regexp.MustCompile(`(?i)\s+(?:remaster(?:ed)?(?:\s+\d{4})?|acoustic|live|deluxe(?:\s+edition)?|bonus\s+track)\s*$`)
	reMultiSpace           = regexp.MustCompile(`\s+`)
)

// ParseTrackList parses a multi-line plain-text list of songs into
// deduplicated TrackQuery entries.
//
// Supported formats include:
//   - "Artist - Track" (and en-dash/em-dash/pipe/tab separators)
//   - Numbered lists ("1. Artist - Track", "2) Artist - Track")
//   - Bulleted lists ("- Artist - Track", "* Artist - Track", "• Artist - Track")
//   - Optional metadata in parentheses/brackets (e.g. "In Flames - Everlost (Part II)",
//     "Metallica - Battery [Master of Puppets]", "Artist - Track (Album: Name)")
func ParseTrackList(raw string) ParseResult {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	lines := strings.Split(normalized, "\n")
	seen := make(map[string]struct{}, len(lines))
	result := ParseResult{
		Queries: make([]TrackQuery, 0, len(lines)),
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		result.InputLines++

		q, ok := parseTrackLine(trimmed)
		if !ok {
			continue
		}

		key := dedupeKey(q)
		if _, exists := seen[key]; exists {
			result.DuplicatesRemoved++
			continue
		}
		seen[key] = struct{}{}
		result.Queries = append(result.Queries, q)
	}

	return result
}

func parseTrackLine(raw string) (TrackQuery, bool) {
	cleaned := stripListPrefix(raw)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return TrackQuery{}, false
	}

	if uri, ok := ParseSpotifyTrackURI(cleaned); ok {
		return TrackQuery{
			RawLine:  raw,
			TrackURI: uri,
		}, true
	}

	// Extract explicit "(Album: ...)" or "[Album: ...]" hints anywhere in line.
	albumHint := ""
	if match := reExplicitAlbum.FindStringSubmatch(cleaned); len(match) == 2 {
		albumHint = strings.TrimSpace(match[1])
		cleaned = strings.TrimSpace(reExplicitAlbum.ReplaceAllString(cleaned, " "))
	}

	artist, title := splitArtistAndTitle(cleaned)
	artist = collapseSpaces(artist)
	title = collapseSpaces(title)

	// Extract trailing "[Album Name]" as an album hint when it does not look
	// like a version/edition tag (e.g., "[Live]", "[Remastered]", "[Part II]").
	if albumHint == "" {
		if match := reTrailingBrack.FindStringSubmatch(title); len(match) == 2 {
			inner := strings.TrimSpace(match[1])
			if inner != "" && !isEditionTag(inner) {
				albumHint = inner
				title = strings.TrimSpace(reTrailingBrack.ReplaceAllString(title, ""))
			}
		}
	}

	if title == "" && artist == "" {
		return TrackQuery{}, false
	}
	if title == "" {
		title = artist
		artist = ""
	}

	return TrackQuery{
		RawLine:   raw,
		Artist:    artist,
		Title:     title,
		AlbumHint: collapseSpaces(albumHint),
	}, true
}

func stripListPrefix(s string) string {
	// Strip at most two prefixes to handle cases like "- 1. Artist - Track".
	for range 2 {
		next := reNumberedPrefix.ReplaceAllString(s, "")
		if next != s {
			s = next
			continue
		}
		next = reBulletPrefix.ReplaceAllString(s, "")
		if next != s {
			s = next
			continue
		}
		break
	}
	return s
}

func splitArtistAndTitle(s string) (artist, title string) {
	// Prefer spaced separators so hyphenated names like "Blink-182" or "Jay-Z" stay intact.
	for _, sep := range []string{" - ", " – ", " — ", " | ", "\t"} {
		if idx := strings.Index(s, sep); idx > 0 {
			left := strings.TrimSpace(s[:idx])
			right := strings.TrimSpace(s[idx+len(sep):])
			if left != "" && right != "" {
				return left, right
			}
		}
	}
	// Fall back to unspaced en-dash or em-dash.
	for _, sep := range []string{"–", "—"} {
		if idx := strings.Index(s, sep); idx > 0 {
			left := strings.TrimSpace(s[:idx])
			right := strings.TrimSpace(s[idx+len(sep):])
			if left != "" && right != "" {
				return left, right
			}
		}
	}
	return "", s
}

func isEditionTag(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	keywords := []string{
		"remaster", "live", "acoustic", "edit", "mix", "remix", "version",
		"deluxe", "explicit", "clean", "demo", "mono", "stereo", "instrumental",
		"bonus", "part", "pt.", "pt ", "feat", "ft.", "ft ", "unplugged",
		"session", "anniversary", "reissue", "single", "extended", "radio",
	}
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func dedupeKey(q TrackQuery) string {
	if q.TrackURI != "" {
		return "uri:" + strings.ToLower(q.TrackURI)
	}
	return normalizeForCompare(q.Artist) + "\x00" + normalizeForCompare(q.Title) + "\x00" + normalizeForCompare(q.AlbumHint)
}

// ParseSpotifyTrackURI parses a Spotify track URI ("spotify:track:<id>") or
// open.spotify.com track URL into canonical "spotify:track:<id>" form.
func ParseSpotifyTrackURI(s string) (string, bool) {
	m := reSpotifyTrackID.FindStringSubmatch(strings.TrimSpace(s))
	if len(m) != 2 {
		return "", false
	}
	return "spotify:track:" + m[1], true
}

// ParseTrackURIs parses a comma-, whitespace-, or newline-separated list of
// Spotify track URIs or URLs, returning deduplicated canonical URIs or the
// first invalid token encountered.
func ParseTrackURIs(raw string) ([]string, string, bool) {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})
	seen := make(map[string]struct{}, len(fields))
	uris := make([]string, 0, len(fields))
	for _, field := range fields {
		token := strings.TrimSpace(field)
		if token == "" {
			continue
		}
		uri, ok := ParseSpotifyTrackURI(token)
		if !ok {
			return nil, token, false
		}
		key := strings.ToLower(uri)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		uris = append(uris, uri)
	}
	return uris, "", true
}

// StrictSearchQuery builds the primary Spotify Search API query using field
// filters: track:<title> artist:<artist>.
func StrictSearchQuery(q TrackQuery) string {
	parts := make([]string, 0, 2)
	if title := strings.TrimSpace(q.Title); title != "" {
		parts = append(parts, "track:"+formatFieldTerm(title))
	}
	if artist := strings.TrimSpace(q.Artist); artist != "" {
		parts = append(parts, "artist:"+formatFieldTerm(artist))
	}
	return strings.Join(parts, " ")
}

// FallbackSearchQuery builds a broader search query by stripping parentheticals,
// bracketed tags, and common edition/remaster markers from the track title.
func FallbackSearchQuery(q TrackQuery) string {
	cleanedTitle := CleanTitleForFallback(q.Title)
	if cleanedTitle == "" {
		cleanedTitle = strings.TrimSpace(q.Title)
	}
	parts := make([]string, 0, 2)
	if artist := strings.TrimSpace(q.Artist); artist != "" {
		parts = append(parts, artist)
	}
	if cleanedTitle != "" {
		parts = append(parts, cleanedTitle)
	}
	return collapseSpaces(strings.Join(parts, " "))
}

// CleanTitleForFallback removes parentheticals, bracketed metadata, and
// trailing edition/remaster suffixes from a track title.
func CleanTitleForFallback(title string) string {
	s := strings.TrimSpace(title)
	s = reParensOrBrack.ReplaceAllString(s, " ")
	s = reDashEdition.ReplaceAllString(s, "")
	// Strip dangling standalone edition words at the end (e.g. "Song Remastered 2012").
	s = stripTrailingEditionWords(s)
	return collapseSpaces(s)
}

func stripTrailingEditionWords(s string) string {
	for {
		next := strings.TrimSpace(reTrailingEditionWords.ReplaceAllString(s, ""))
		if next == s || next == "" {
			break
		}
		s = next
	}
	return s
}

func formatFieldTerm(term string) string {
	term = strings.ReplaceAll(strings.TrimSpace(term), `"`, "")
	term = collapseSpaces(term)
	if strings.ContainsRune(term, ' ') {
		return fmt.Sprintf(`"%s"`, term)
	}
	return term
}

// ClassifyCandidates scores and ranks candidate tracks for q and classifies the
// outcome as matched, ambiguous (retaining up to 3 alternatives), or unmatched.
func ClassifyCandidates(q TrackQuery, candidates []Track, usedFallback bool) TrackResolution {
	res := TrackResolution{
		Query:        q,
		Status:       ResolutionUnmatched,
		UsedFallback: usedFallback,
	}
	if len(candidates) == 0 {
		return res
	}

	// Deduplicate by URI while preserving first-seen order.
	seen := make(map[string]struct{}, len(candidates))
	scored := make([]ScoredTrack, 0, len(candidates))
	for _, cand := range candidates {
		uri := strings.TrimSpace(cand.URI)
		if uri != "" {
			if _, ok := seen[uri]; ok {
				continue
			}
			seen[uri] = struct{}{}
		}
		scored = append(scored, ScoredTrack{
			Track: cand,
			Score: ScoreTrackCandidate(q, cand),
		})
	}
	if len(scored) == 0 {
		return res
	}

	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].Score > scored[j].Score
	})

	best := scored[0]
	if best.Score >= MatchConfidenceThreshold {
		match := best
		res.Status = ResolutionMatched
		res.Match = &match
		return res
	}

	if best.Score >= AmbiguousConfidenceThreshold {
		res.Status = ResolutionAmbiguous
		limit := min(len(scored), MaxAmbiguousAlternatives)
		res.Alternatives = make([]ScoredTrack, 0, limit)
		for i := range limit {
			if scored[i].Score >= AmbiguousConfidenceThreshold*0.6 {
				res.Alternatives = append(res.Alternatives, scored[i])
			}
		}
		if len(res.Alternatives) == 0 {
			res.Alternatives = append(res.Alternatives, best)
		}
		return res
	}

	return res
}

// ScoreTrackCandidate computes a similarity score in [0, 1] between a parsed
// TrackQuery and a candidate Spotify Track.
func ScoreTrackCandidate(q TrackQuery, candidate Track) float64 {
	titleScore := scoreTitle(q.Title, candidate.Title)

	if strings.TrimSpace(q.Artist) == "" {
		// Without an artist constraint we cannot confirm artist identity with
		// high confidence; cap below MatchConfidenceThreshold so the user reviews it.
		score := titleScore * 0.80
		if q.AlbumHint != "" {
			albumSim := stringSimilarity(normalizeForCompare(q.AlbumHint), normalizeForCompare(candidate.Album))
			if albumSim >= 0.80 {
				score = math.Min(0.84, score+0.04)
			}
		}
		return roundScore(clamp01(score))
	}

	artistScore := scoreArtist(q.Artist, candidate)
	score := 0.55*titleScore + 0.45*artistScore

	// Guardrails: strongly penalize when either artist or title is clearly wrong
	// (e.g., cover/tribute artist with identical song title, or right artist with wrong song).
	if artistScore < 0.35 || titleScore < 0.35 {
		score *= 0.50
	} else if artistScore < 0.65 || titleScore < 0.65 {
		score = math.Min(score, MatchConfidenceThreshold-0.05)
	}

	// When an explicit album hint is present, blend it cleanly so matching
	// editions outrank non-matching editions without clamping both to 1.0.
	if q.AlbumHint != "" {
		albumSim := 0.0
		if candidate.Album != "" {
			albumSim = stringSimilarity(normalizeForCompare(q.AlbumHint), normalizeForCompare(candidate.Album))
		}
		score = 0.95*score + 0.05*albumSim
	}

	return roundScore(clamp01(score))
}

func scoreTitle(queryTitle, candidateTitle string) float64 {
	qFull := normalizeTitle(queryTitle)
	cFull := normalizeTitle(candidateTitle)
	if qFull == "" || cFull == "" {
		return 0
	}
	if qFull == cFull {
		return 1.0
	}

	qClean := normalizeTitle(CleanTitleForFallback(queryTitle))
	cClean := normalizeTitle(CleanTitleForFallback(candidateTitle))
	if qClean == "" {
		qClean = qFull
	}
	if cClean == "" {
		cClean = cFull
	}

	fullSim := stringSimilarity(qFull, cFull)
	cleanSim := stringSimilarity(qClean, cClean)

	queryHasModifier := qFull != qClean
	candHasModifier := cFull != cClean

	var score float64
	switch {
	case !queryHasModifier && candHasModifier && qClean == cClean:
		// Candidate is e.g. "Song - 2011 Remaster" while query is "Song".
		score = 0.94
		score -= unwantedVariantPenalty(queryTitle, candidateTitle)
	case queryHasModifier:
		// Query specifies a part/version (e.g. "Everlost (Part II)").
		// Weight full comparison heavily so "Part I" doesn't score as exact for "Part II".
		score = 0.65*fullSim + 0.35*cleanSim
		if hasConflictingPartNumber(qFull, cFull) {
			score = math.Min(score, 0.60)
		}
	default:
		score = math.Max(fullSim, 0.90*cleanSim)
		score -= unwantedVariantPenalty(queryTitle, candidateTitle)
	}

	return clamp01(score)
}

func unwantedVariantPenalty(queryTitle, candidateTitle string) float64 {
	qLower := strings.ToLower(queryTitle)
	cLower := strings.ToLower(candidateTitle)

	heavyVariants := []string{"karaoke", "tribute", "cover", "originally performed", "made famous"}
	for _, kw := range heavyVariants {
		if strings.Contains(cLower, kw) && !strings.Contains(qLower, kw) {
			return 0.25
		}
	}

	lightVariants := []string{"live", "remix", "instrumental", "acoustic", "demo", "sped up", "slowed"}
	for _, kw := range lightVariants {
		if containsWord(cLower, kw) && !containsWord(qLower, kw) {
			return 0.12
		}
	}
	return 0
}

var rePartNumber = regexp.MustCompile(`\b(?:part|pt)\s+(\d+)\b`)

func hasConflictingPartNumber(qNorm, cNorm string) bool {
	qm := rePartNumber.FindStringSubmatch(qNorm)
	cm := rePartNumber.FindStringSubmatch(cNorm)
	if len(qm) == 2 && len(cm) == 2 {
		return qm[1] != cm[1]
	}
	return false
}

func scoreArtist(queryArtist string, candidate Track) float64 {
	qNorm := normalizeForCompare(queryArtist)
	if qNorm == "" {
		return 0
	}
	qNoThe := stripLeadingThe(qNorm)

	names := make([]string, 0, len(candidate.Artists)+2)
	if candidate.Artist != "" {
		names = append(names, candidate.Artist)
	}
	names = append(names, candidate.Artists...)
	if len(candidate.Artists) > 1 {
		names = append(names, strings.Join(candidate.Artists, " "))
	}

	best := 0.0
	for _, name := range names {
		cNorm := normalizeForCompare(name)
		if cNorm == "" {
			continue
		}
		if qNorm == cNorm {
			return 1.0
		}
		cNoThe := stripLeadingThe(cNorm)
		if qNoThe != "" && qNoThe == cNoThe {
			best = math.Max(best, 0.96)
			continue
		}
		sim := math.Max(stringSimilarity(qNorm, cNorm), stringSimilarity(qNoThe, cNoThe)*0.96)
		best = math.Max(best, sim)
	}
	return best
}

// ChunkURIs splits a slice of Spotify URIs into sequential batches of at most
// batchSize elements, skipping empty strings. If batchSize <= 0,
// MaxPlaylistBatchSize (100) is used.
func ChunkURIs(uris []string, batchSize int) [][]string {
	if batchSize <= 0 {
		batchSize = MaxPlaylistBatchSize
	}
	filtered := make([]string, 0, len(uris))
	for _, uri := range uris {
		if trimmed := strings.TrimSpace(uri); trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	if len(filtered) == 0 {
		return nil
	}

	batches := make([][]string, 0, (len(filtered)+batchSize-1)/batchSize)
	for start := 0; start < len(filtered); start += batchSize {
		end := min(start+batchSize, len(filtered))
		batch := make([]string, end-start)
		copy(batch, filtered[start:end])
		batches = append(batches, batch)
	}
	return batches
}

func normalizeTitle(s string) string {
	n := normalizeForCompare(s)
	// Normalize common part notations so "Part II" and "Pt. 2" compare closely.
	tokens := strings.Fields(n)
	for i, tok := range tokens {
		switch tok {
		case "pt":
			tokens[i] = "part"
		case "i":
			if i > 0 && tokens[i-1] == "part" {
				tokens[i] = "1"
			}
		case "ii":
			tokens[i] = "2"
		case "iii":
			tokens[i] = "3"
		case "iv":
			tokens[i] = "4"
		case "v":
			if i > 0 && tokens[i-1] == "part" {
				tokens[i] = "5"
			}
		}
	}
	return strings.Join(tokens, " ")
}

func normalizeForCompare(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "&", " and ")
	s = strings.ReplaceAll(s, "'", "")
	s = strings.ReplaceAll(s, "’", "")

	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range s {
		r = foldAccent(r)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func foldAccent(r rune) rune {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å':
		return 'a'
	case 'ç':
		return 'c'
	case 'è', 'é', 'ê', 'ë':
		return 'e'
	case 'ì', 'í', 'î', 'ï':
		return 'i'
	case 'ñ':
		return 'n'
	case 'ò', 'ó', 'ô', 'õ', 'ö', 'ø':
		return 'o'
	case 'ù', 'ú', 'û', 'ü':
		return 'u'
	case 'ý', 'ÿ':
		return 'y'
	default:
		return r
	}
}

func stripLeadingThe(s string) string {
	if strings.HasPrefix(s, "the ") && len(s) > 4 {
		return strings.TrimPrefix(s, "the ")
	}
	return s
}

func containsWord(text, word string) bool {
	if strings.ContainsRune(word, ' ') {
		return strings.Contains(text, word)
	}
	for _, tok := range strings.Fields(normalizeForCompare(text)) {
		if tok == word {
			return true
		}
	}
	return false
}

func stringSimilarity(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1.0
	}

	levSim := levenshteinSimilarity(a, b)
	tokSim := tokenDiceSimilarity(a, b)
	combined := 0.50*levSim + 0.50*tokSim

	// Slight containment lift when one string is a clean word-boundary prefix/substring.
	if len(a) >= 4 && len(b) >= 4 {
		shorter, longer := a, b
		if len(a) > len(b) {
			shorter, longer = b, a
		}
		if strings.Contains(" "+longer+" ", " "+shorter+" ") {
			ratio := float64(len(shorter)) / float64(len(longer))
			containment := 0.65 + 0.30*ratio
			if containment > combined {
				combined = containment
			}
		}
	}

	return clamp01(combined)
}

func levenshteinSimilarity(a, b string) float64 {
	ra := []rune(a)
	rb := []rune(b)
	maxLen := max(len(ra), len(rb))
	if maxLen == 0 {
		return 1.0
	}
	dist := levenshteinDistance(ra, rb)
	return 1.0 - float64(dist)/float64(maxLen)
}

func levenshteinDistance(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(
				prev[j]+1,
				min(curr[j-1]+1, prev[j-1]+cost),
			)
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}

func tokenDiceSimilarity(a, b string) float64 {
	ta := strings.Fields(a)
	tb := strings.Fields(b)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	counts := make(map[string]int, len(ta))
	for _, t := range ta {
		counts[t]++
	}
	overlap := 0
	for _, t := range tb {
		if counts[t] > 0 {
			overlap++
			counts[t]--
		}
	}
	return float64(2*overlap) / float64(len(ta)+len(tb))
}

func collapseSpaces(s string) string {
	return strings.TrimSpace(reMultiSpace.ReplaceAllString(s, " "))
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func roundScore(v float64) float64 {
	return math.Round(v*1000) / 1000
}
