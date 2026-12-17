package parser

import "testing"

func TestRenameBatchMatchesRenameJS(t *testing.T) {
	input := []string{
		"🇭🇰HK-01",
		"🇭🇰HK-01 · 优秀入口",
		"🇨🇳TW-01",
		"🇨🇳TW-02[Residential]",
		"🇯🇵JP-01",
		"🇬🇧UK-01",
		"🇩🇪DE-01",
		"🇺🇸US-01",
		"🇸🇬SG-01",
	}

	got := RenameBatch(input, "【ASH10】")
	want := []string{
		"🇭🇰 【ASH10】 香港 01",
		"🇭🇰 【ASH10】 香港 02",
		"🇨🇳 【ASH10】 台湾 01",
		"🇨🇳 【ASH10】 台湾 02",
		"🇯🇵 【ASH10】 日本 01",
		"🇬🇧 【ASH10】 英国 01",
		"🇩🇪 【ASH10】 德国 01",
		"🇺🇸 【ASH10】 美国 01",
		"🇸🇬 【ASH10】 新加坡 01",
	}

	for i := range want {
		if got[i].Renamed != want[i] {
			t.Errorf("index %d (%s): got %q, want %q", i, input[i], got[i].Renamed, want[i])
		}
	}

	// Empty prefix omits prefix cleanly
	gotNoPrefix := RenameBatch([]string{"🇭🇰HK-01", "🇯🇵JP-01"}, "")
	if gotNoPrefix[0].Renamed != "🇭🇰 香港 01" || gotNoPrefix[1].Renamed != "🇯🇵 日本 01" {
		t.Fatalf("unexpected empty-prefix rename: %+v", gotNoPrefix)
	}
}
