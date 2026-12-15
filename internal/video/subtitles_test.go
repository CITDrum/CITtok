package video

import (
	"strings"
	"testing"
)

func TestToWebVTTFromSRT(t *testing.T) {
	srt := "\xef\xbb\xbf1\r\n00:00:01,000 --> 00:00:03,5\r\nHello <i>class</i>\r\nsecond line\r\n\r\n2\r\n0:00:04,200 --> 0:00:06,000\r\nBye --> now\r\n"
	vtt, text, err := ToWebVTT([]byte(srt))
	if err != nil {
		t.Fatal(err)
	}
	got := string(vtt)
	for _, want := range []string{"WEBVTT\n", "00:00:01.000 --> 00:00:03.500\nHello <i>class</i>\nsecond line\n",
		"00:00:04.200 --> 00:00:06.000\nBye → now\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(text, "<i>") || !strings.Contains(text, "Hello") {
		t.Errorf("text for the filter = %q", text)
	}
}

func TestToWebVTTKeepsSettingsAndDropsJunk(t *testing.T) {
	in := "WEBVTT\n\nSTYLE\n::cue { color: red }\n\nNOTE hi\n\nintro\n00:01.000 --> 00:02.000 align:start line:10%\nHi\n"
	vtt, _, err := ToWebVTT([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(vtt), "STYLE") || strings.Contains(string(vtt), "NOTE") {
		t.Errorf("kept extra blocks:\n%s", vtt)
	}
	if !strings.Contains(string(vtt), "00:01.000 --> 00:02.000 align:start line:10%\nHi\n") {
		t.Errorf("cue lost:\n%s", vtt)
	}
}

func TestToWebVTTRejectsNonSubtitles(t *testing.T) {
	for _, in := range []string{"", "hello there", "<html><script>alert(1)</script>"} {
		if _, _, err := ToWebVTT([]byte(in)); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
	if _, _, err := ToWebVTT(make([]byte, MaxSubtitleBytes+1)); err == nil {
		t.Error("accepted an oversized file")
	}
}
