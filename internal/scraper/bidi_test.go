package scraper

import "testing"

func TestIsRTLLang(t *testing.T) {
	rtl := []string{"ara", "ar", "arb", "heb", "he", "iw", "fas", "per", "fa", "urd", "ur", "ar-SA", "he_IL", " ARA "}
	for _, lang := range rtl {
		if !IsRTLLang(lang) {
			t.Errorf("IsRTLLang(%q) = false, want true", lang)
		}
	}

	ltr := []string{"", "eng", "en", "jpn", "spa", "fre", "ger", "dut"}
	for _, lang := range ltr {
		if IsRTLLang(lang) {
			t.Errorf("IsRTLLang(%q) = true, want false", lang)
		}
	}
}

func TestFixRTLVisualTyping(t *testing.T) {
	t.Run("non-RTL languages return input unchanged", func(t *testing.T) {
		in := "!مرحبا\n00:00:01,000 --> 00:00:02,000\nHello!"
		if got := FixRTLVisualTyping(in, "eng"); got != in {
			t.Fatalf("got %q, want unchanged %q", got, in)
		}
	})

	t.Run("Arabic misplaced terminal punctuation and enclosures", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
			want string
		}{
			{
				name: "plain Arabic wrapped in RLE PDF",
				in:   "مرحبا بكم",
				want: "\u202Bمرحبا بكم\u202C",
			},
			{
				name: "leading exclamation moved to end",
				in:   "!مرحبا بكم",
				want: "\u202Bمرحبا بكم!\u202C",
			},
			{
				name: "leading Arabic question mark moved to end",
				in:   "؟كيف حالك",
				want: "\u202Bكيف حالك؟\u202C",
			},
			{
				name: "leading period and comma and colon moved to end",
				in:   ":انتبه",
				want: "\u202Bانتبه:\u202C",
			},
			{
				name: "leading ellipsis moved to end when none at end",
				in:   "...حسناً",
				want: "\u202Bحسناً...\u202C",
			},
			{
				name: "continuation ellipsis on both ends preserved",
				in:   "...وتابعنا...",
				want: "\u202B...وتابعنا...\u202C",
			},
			{
				name: "inverted parentheses flipped",
				in:   ")ملاحظة مهمة(",
				want: "\u202B(ملاحظة مهمة)\u202C",
			},
			{
				name: "inverted brackets and braces and guillemets flipped",
				in:   "»!كلام مهم«",
				want: "\u202B«كلام مهم!»\u202C",
			},
			{
				name: "inverted square brackets and curly braces flipped",
				in:   "]نعم[ و }لا{",
				want: "\u202B]نعم[ و }لا{\u202C", // separate spans not blindly inverted
			},
			{
				name: "single outer square bracket inverted",
				in:   "]نعم[",
				want: "\u202B[نعم]\u202C",
			},
			{
				name: "single outer curly brace inverted",
				in:   "}نعم{",
				want: "\u202B{نعم}\u202C",
			},
			{
				name: "leading punctuation inside double quotes",
				in:   "\"!نعم\"",
				want: "\u202B\"نعم!\"\u202C",
			},
			{
				name: "leading punctuation outside double quotes",
				in:   "!\"نعم\"",
				want: "\u202B\"نعم\"!\u202C",
			},
			{
				name: "leading punctuation inside single quotes",
				in:   "'؟ماذا'",
				want: "\u202B'ماذا؟'\u202C",
			},
			{
				name: "inner mixed Latin and numbers preserved cleanly",
				in:   "!حلقة One Piece 1080p",
				want: "\u202Bحلقة One Piece 1080p!\u202C",
			},
			{
				name: "inner Latin parenthetical preserved cleanly",
				in:   "لوس أنجلوس (Los Angeles)!",
				want: "\u202Bلوس أنجلوس (Los Angeles)!\u202C",
			},
			{
				name: "dialogue hyphen preserved",
				in:   "- !مرحبا\n- أهلاً!",
				want: "\u202B- مرحبا!\u202C\n\u202B- أهلاً!\u202C",
			},
			{
				name: "HTML italic wrapper preserved outside RLE PDF",
				in:   "<i>!همسة</i>",
				want: "<i>\u202Bهمسة!\u202C</i>",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := FixRTLVisualTyping(tc.in, "ara")
				if got != tc.want {
					t.Fatalf("got %q, want %q", got, tc.want)
				}
				// Verify idempotency.
				if again := FixRTLVisualTyping(got, "ara"); again != got {
					t.Fatalf("not idempotent: second pass %q != first pass %q", again, got)
				}
			})
		}
	})

	t.Run("Hebrew visual-LTR fixes", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{"!שלום עולם", "\u202Bשלום עולם!\u202C"},
			{"?מה שלומך", "\u202Bמה שלומך?\u202C"},
			{")!בסדר(", "\u202B(בסדר!)\u202C"},
			{"שלום One Piece 123", "\u202Bשלום One Piece 123\u202C"},
		}
		for _, tc := range cases {
			if got := FixRTLVisualTyping(tc.in, "heb"); got != tc.want {
				t.Fatalf("FixRTLVisualTyping(%q, heb) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("strips stale explicit BiDi marks and leaves timestamps and LTR lines unwrapped", func(t *testing.T) {
		in := "1\n00:00:01,000 --> 00:00:02,000\n\u200E\u202A!مرحبا\u202C\u200F\n100% OK\n\n2\n00:00:03.000 --> 00:00:04.000\n\u2066שלום!\u2069"
		want := "1\n00:00:01,000 --> 00:00:02,000\n\u202Bمرحبا!\u202C\n100% OK\n\n2\n00:00:03.000 --> 00:00:04.000\n\u202Bשלום!\u202C"

		if got := FixRTLVisualTyping(in, "ara"); got != want {
			t.Fatalf("got:\n%q\nwant:\n%q", got, want)
		}
	})
}
