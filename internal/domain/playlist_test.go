package domain

import (
	"fmt"
	"testing"
)

func TestParseTrackList(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		input          string
		wantQueries    []TrackQuery
		wantInputLines int
		wantDupes      int
	}{
		{
			name: "common formats numbered bulleted parentheticals album hints blanks and duplicates",
			input: `
  Metallica - Master of Puppets  
1. In Flames - Everlost (Part II)
2) Blink-182 - All the Small Things
- Opeth - Bleak [Blackwater Park]
* Dark Tranquillity – Punish My Heaven (Album: The Gallery)
• Jay-Z — 99 Problems
   
metallica - master of puppets
03. In Flames - Everlost (Part II)
#4. Gojira - Flying Whales [Live]
`,
			wantInputLines: 9,
			wantDupes:      2,
			wantQueries: []TrackQuery{
				{RawLine: "Metallica - Master of Puppets", Artist: "Metallica", Title: "Master of Puppets"},
				{RawLine: "1. In Flames - Everlost (Part II)", Artist: "In Flames", Title: "Everlost (Part II)"},
				{RawLine: "2) Blink-182 - All the Small Things", Artist: "Blink-182", Title: "All the Small Things"},
				{RawLine: "- Opeth - Bleak [Blackwater Park]", Artist: "Opeth", Title: "Bleak", AlbumHint: "Blackwater Park"},
				{RawLine: "* Dark Tranquillity – Punish My Heaven (Album: The Gallery)", Artist: "Dark Tranquillity", Title: "Punish My Heaven", AlbumHint: "The Gallery"},
				{RawLine: "• Jay-Z — 99 Problems", Artist: "Jay-Z", Title: "99 Problems"},
				{RawLine: "#4. Gojira - Flying Whales [Live]", Artist: "Gojira", Title: "Flying Whales [Live]"},
			},
		},
		{
			name:           "windows crlf and title-only lines",
			input:          "Bohemian Rhapsody\r\n\r\nQueen - Don't Stop Me Now\r\n",
			wantInputLines: 2,
			wantDupes:      0,
			wantQueries: []TrackQuery{
				{RawLine: "Bohemian Rhapsody", Artist: "", Title: "Bohemian Rhapsody"},
				{RawLine: "Queen - Don't Stop Me Now", Artist: "Queen", Title: "Don't Stop Me Now"},
			},
		},
		{
			name:           "numeric band names are not stripped as list indices",
			input:          "311 - Amber\n1975 - Somebody Else",
			wantInputLines: 2,
			wantDupes:      0,
			wantQueries: []TrackQuery{
				{RawLine: "311 - Amber", Artist: "311", Title: "Amber"},
				{RawLine: "1975 - Somebody Else", Artist: "1975", Title: "Somebody Else"},
			},
		},
		{
			name:           "empty and whitespace only input",
			input:          "   \n\t\r\n  ",
			wantInputLines: 0,
			wantDupes:      0,
			wantQueries:    []TrackQuery{},
		},
		{
			name:           "pre-resolved spotify track URIs and URLs deduplicate",
			input:          "spotify:track:abc123\nhttps://open.spotify.com/track/abc123?si=xyz\nhttps://open.spotify.com/intl-en/track/def456",
			wantInputLines: 3,
			wantDupes:      1,
			wantQueries: []TrackQuery{
				{RawLine: "spotify:track:abc123", TrackURI: "spotify:track:abc123"},
				{RawLine: "https://open.spotify.com/intl-en/track/def456", TrackURI: "spotify:track:def456"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := ParseTrackList(tc.input)
			if got.InputLines != tc.wantInputLines {
				t.Fatalf("InputLines = %d, want %d", got.InputLines, tc.wantInputLines)
			}
			if got.DuplicatesRemoved != tc.wantDupes {
				t.Fatalf("DuplicatesRemoved = %d, want %d", got.DuplicatesRemoved, tc.wantDupes)
			}
			if len(got.Queries) != len(tc.wantQueries) {
				t.Fatalf("len(Queries) = %d, want %d (got=%+v)", len(got.Queries), len(tc.wantQueries), got.Queries)
			}
			for i := range tc.wantQueries {
				if got.Queries[i] != tc.wantQueries[i] {
					t.Errorf("Queries[%d] = %+v, want %+v", i, got.Queries[i], tc.wantQueries[i])
				}
			}
		})
	}
}

func TestSearchQueryBuilders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		query        TrackQuery
		wantStrict   string
		wantFallback string
	}{
		{
			name:         "single word artist and track",
			query:        TrackQuery{Artist: "Coldplay", Title: "Yellow"},
			wantStrict:   "track:Yellow artist:Coldplay",
			wantFallback: "Coldplay Yellow",
		},
		{
			name:         "multi word artist and parenthetical track",
			query:        TrackQuery{Artist: "In Flames", Title: "Everlost (Part II)"},
			wantStrict:   `track:"Everlost (Part II)" artist:"In Flames"`,
			wantFallback: "In Flames Everlost",
		},
		{
			name:         "remaster and acoustic tags stripped in fallback",
			query:        TrackQuery{Artist: "Metallica", Title: "Battery - 2017 Remastered"},
			wantStrict:   `track:"Battery - 2017 Remastered" artist:Metallica`,
			wantFallback: "Metallica Battery",
		},
		{
			name:         "trailing standalone remastered word stripped",
			query:        TrackQuery{Artist: "Nirvana", Title: "Come As You Are Acoustic"},
			wantStrict:   `track:"Come As You Are Acoustic" artist:Nirvana`,
			wantFallback: "Nirvana Come As You Are",
		},
		{
			name:         "title only query",
			query:        TrackQuery{Title: "Bohemian Rhapsody (Remastered 2011)"},
			wantStrict:   `track:"Bohemian Rhapsody (Remastered 2011)"`,
			wantFallback: "Bohemian Rhapsody",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := StrictSearchQuery(tc.query); got != tc.wantStrict {
				t.Errorf("StrictSearchQuery = %q, want %q", got, tc.wantStrict)
			}
			if got := FallbackSearchQuery(tc.query); got != tc.wantFallback {
				t.Errorf("FallbackSearchQuery = %q, want %q", got, tc.wantFallback)
			}
		})
	}
}

func TestClassifyCandidates(t *testing.T) {
	t.Parallel()

	t.Run("picks best scored match instead of blind first result", func(t *testing.T) {
		t.Parallel()

		q := TrackQuery{Artist: "Metallica", Title: "Master of Puppets"}
		candidates := []Track{
			{URI: "spotify:track:karaoke", Title: "Master of Puppets (Karaoke Version)", Artist: "Karaoke Band", Album: "Metal Karaoke"},
			{URI: "spotify:track:live", Title: "Master of Puppets (Live)", Artist: "Metallica", Album: "S&M"},
			{URI: "spotify:track:exact", Title: "Master of Puppets (Remastered)", Artist: "Metallica", Album: "Master of Puppets (Remastered)"},
		}

		res := ClassifyCandidates(q, candidates, false)
		if res.Status != ResolutionMatched {
			t.Fatalf("status = %q, want matched (res=%+v)", res.Status, res)
		}
		if res.Match == nil || res.Match.Track.URI != "spotify:track:exact" {
			t.Fatalf("matched track = %+v, want spotify:track:exact", res.Match)
		}
	})

	t.Run("distinguishes part numbers and matches roman numeral equivalents", func(t *testing.T) {
		t.Parallel()

		q := TrackQuery{Artist: "In Flames", Title: "Everlost (Part II)"}

		// Part I alone should not blindly pass as high-confidence matched for Part II.
		wrongPart := ClassifyCandidates(q, []Track{
			{URI: "spotify:track:part1", Title: "Everlost (Part I)", Artist: "In Flames", Album: "Lunar Strain"},
		}, true)
		if wrongPart.Status == ResolutionMatched {
			t.Fatalf("expected Part I to not be high-confidence match for Part II, got %+v", wrongPart)
		}

		// Pt. 2 should match Part II cleanly.
		rightPart := ClassifyCandidates(q, []Track{
			{URI: "spotify:track:part1", Title: "Everlost (Part I)", Artist: "In Flames", Album: "Lunar Strain"},
			{URI: "spotify:track:part2", Title: "Everlost (Pt. 2)", Artist: "In Flames", Album: "Lunar Strain"},
		}, true)
		if rightPart.Status != ResolutionMatched || rightPart.Match == nil || rightPart.Match.Track.URI != "spotify:track:part2" {
			t.Fatalf("expected Pt. 2 to match Part II, got %+v", rightPart)
		}
	})

	t.Run("ambiguous retains at most top 3 deduplicated alternatives", func(t *testing.T) {
		t.Parallel()

		q := TrackQuery{Title: "One"} // title-only -> capped below high confidence
		candidates := []Track{
			{URI: "spotify:track:1", Title: "One", Artist: "Metallica", Album: "...And Justice for All"},
			{URI: "spotify:track:1", Title: "One", Artist: "Metallica", Album: "...And Justice for All"}, // duplicate URI
			{URI: "spotify:track:2", Title: "One", Artist: "U2", Album: "Achtung Baby"},
			{URI: "spotify:track:3", Title: "One", Artist: "Johnny Cash", Album: "American III"},
			{URI: "spotify:track:4", Title: "One", Artist: "Three Dog Night", Album: "Three Dog Night"},
		}

		res := ClassifyCandidates(q, candidates, false)
		if res.Status != ResolutionAmbiguous {
			t.Fatalf("status = %q, want ambiguous", res.Status)
		}
		if len(res.Alternatives) != 3 {
			t.Fatalf("len(Alternatives) = %d, want 3", len(res.Alternatives))
		}
		if res.Alternatives[0].Track.URI != "spotify:track:1" || res.Alternatives[1].Track.URI != "spotify:track:2" || res.Alternatives[2].Track.URI != "spotify:track:3" {
			t.Fatalf("unexpected alternatives order/dedupe: %+v", res.Alternatives)
		}
	})

	t.Run("album hint breaks ties between editions", func(t *testing.T) {
		t.Parallel()

		q := TrackQuery{Artist: "Opeth", Title: "Bleak", AlbumHint: "Blackwater Park"}
		candidates := []Track{
			{URI: "spotify:track:live", Title: "Bleak", Artist: "Opeth", Album: "The Roundhouse Tapes"},
			{URI: "spotify:track:studio", Title: "Bleak", Artist: "Opeth", Album: "Blackwater Park"},
		}

		res := ClassifyCandidates(q, candidates, false)
		if res.Status != ResolutionMatched || res.Match == nil || res.Match.Track.URI != "spotify:track:studio" {
			t.Fatalf("expected album hint to prefer studio edition, got %+v", res)
		}
	})

	t.Run("completely unrelated results are unmatched", func(t *testing.T) {
		t.Parallel()

		q := TrackQuery{Artist: "In Flames", Title: "Everlost (Part II)"}
		res := ClassifyCandidates(q, []Track{
			{URI: "spotify:track:unrelated", Title: "Shape of You", Artist: "Ed Sheeran", Album: "Divide"},
		}, true)
		if res.Status != ResolutionUnmatched {
			t.Fatalf("status = %q, want unmatched (res=%+v)", res.Status, res)
		}
	})

	t.Run("multi-artist tracks match featured or secondary artists", func(t *testing.T) {
		t.Parallel()

		q := TrackQuery{Artist: "Daft Punk", Title: "Starboy"}
		res := ClassifyCandidates(q, []Track{
			{URI: "spotify:track:starboy", Title: "Starboy", Artist: "The Weeknd", Artists: []string{"The Weeknd", "Daft Punk"}, Album: "Starboy"},
		}, false)
		if res.Status != ResolutionMatched {
			t.Fatalf("expected multi-artist match, got %+v", res)
		}
	})
}

func TestChunkURIs(t *testing.T) {
	t.Parallel()

	makeURIs := func(n int) []string {
		out := make([]string, n)
		for i := range n {
			out[i] = fmt.Sprintf("spotify:track:%03d", i+1)
		}
		return out
	}

	tests := []struct {
		name      string
		uris      []string
		batchSize int
		wantSizes []int
	}{
		{
			name:      "empty input",
			uris:      nil,
			batchSize: 100,
			wantSizes: nil,
		},
		{
			name:      "skips blank uris",
			uris:      []string{"", "  ", "spotify:track:1", "spotify:track:2"},
			batchSize: 100,
			wantSizes: []int{2},
		},
		{
			name:      "exact 100 tracks fits in one batch",
			uris:      makeURIs(100),
			batchSize: 100,
			wantSizes: []int{100},
		},
		{
			name:      "101 tracks splits into 100 and 1",
			uris:      makeURIs(101),
			batchSize: 100,
			wantSizes: []int{100, 1},
		},
		{
			name:      "250 tracks splits into 100 100 50 with default batch size",
			uris:      makeURIs(250),
			batchSize: 0,
			wantSizes: []int{100, 100, 50},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := ChunkURIs(tc.uris, tc.batchSize)
			if len(got) != len(tc.wantSizes) {
				t.Fatalf("len(batches) = %d, want %d", len(got), len(tc.wantSizes))
			}
			for i, wantSize := range tc.wantSizes {
				if len(got[i]) != wantSize {
					t.Errorf("len(batches[%d]) = %d, want %d", i, len(got[i]), wantSize)
				}
			}
		})
	}
}
