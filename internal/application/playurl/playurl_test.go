package playurl

import (
	"strings"
	"testing"
)

type fakeSigner struct{}

func (fakeSigner) Enabled() bool { return true }
func (fakeSigner) SignToken(app, stream string) (string, int64, bool) {
	return "tok_" + app + "_" + stream, 1700000000, true
}

func TestCloudPlaybackURLs(t *testing.T) {
	Configure(nil)
	defer Configure(nil)

	n := Node{IP: "10.0.0.8", HTTPPort: 8080, RTSPPort: 9554}
	rtsp, flv := CloudPlaybackURLs(n, "playback", "KEY_7", 1500, 3500)
	if want := "rtsp://10.0.0.8:9554/playback/KEY_7?start=1500"; rtsp != want {
		t.Errorf("rtsp = %q, want %q", rtsp, want)
	}
	// FLV start/end 用秒：1500ms→1s，结束 5000ms→5s
	if want := "http://10.0.0.8:8080/playback/KEY_7.flv?start=1&end=5"; flv != want {
		t.Errorf("flv = %q, want %q", flv, want)
	}

	// 启用签名后，云端回放地址必须与直播一样带 token/exp（ZMF 对 app=playback 同样验签）。
	Configure(fakeSigner{})
	rtsp, flv = CloudPlaybackURLs(n, "playback", "KEY_7", 1500, 3500)
	if !strings.Contains(rtsp, "&token=tok_playback_KEY_7&exp=1700000000") {
		t.Errorf("rtsp 未带签名: %q", rtsp)
	}
	if !strings.Contains(flv, "&token=tok_playback_KEY_7&exp=1700000000") {
		t.Errorf("flv 未带签名: %q", flv)
	}
}

func TestNodeDefaultRTSPPort(t *testing.T) {
	n := Node{IP: "10.0.0.8", HTTPPort: 8080}
	if got := n.rtspBase(); got != "rtsp://10.0.0.8:554" {
		t.Errorf("rtspBase = %q", got)
	}
	urls := LiveURLs(n, "live", "S")
	if urls["rtsp"] != "rtsp://10.0.0.8:554/live/S" {
		t.Errorf("rtsp live = %q", urls["rtsp"])
	}
	if urls["ws"] != "ws://10.0.0.8:8080/live/S.flv" {
		t.Errorf("ws live = %q", urls["ws"])
	}
}

func TestCloudPlayBase(t *testing.T) {
	got := CloudPlayBase(Node{IP: "10.0.0.8", HTTPPort: 8080}, "KEY")
	if want := "http://10.0.0.8:8080/playback/KEY"; got != want {
		t.Errorf("CloudPlayBase = %q, want %q", got, want)
	}
}
