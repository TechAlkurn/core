package config

import (
	"strings"
	"sync"

	"github.com/TechAlkurn/core/lib"
)

// LiveConfig holds the MediaMTX endpoints used for live broadcasting.
//
// Internal URLs are how chatdit talks to MediaMTX (compose network);
// public URLs are what browsers / OBS are given (usually behind nginx/TLS).
type LiveConfig struct {
	APIURL         string // MediaMTX control API, never public (e.g. http://mediamtx:9997)
	PlaybackAPIURL string // MediaMTX playback server, internal (e.g. http://mediamtx:9996)

	WebRTCURL   string // public WHIP/WHEP base (e.g. https://live.chatdit.com)
	HLSURL      string // public HLS base (e.g. https://live.chatdit.com/hls)
	PlaybackURL string // public recordings base (e.g. https://live.chatdit.com/playback)
	RTMPURL     string // public RTMP ingest base (e.g. rtmp://live.chatdit.com:1935)
	SRTURL      string // public SRT ingest base (e.g. srt://live.chatdit.com:8890)

	// HookSecret authenticates MediaMTX -> chatdit callbacks and chatdit -> MediaMTX API calls.
	HookSecret string
	// StreamSecret signs per-stream publish tokens (HMAC); rotating it revokes every token.
	StreamSecret string
}

var (
	liveOnce sync.Once
	liveCfg  LiveConfig
)

// Live returns the live streaming config, read from env on first use
// (env is loaded in main.init, after package init).
func Live() LiveConfig {
	liveOnce.Do(func() {
		trim := func(key, def string) string {
			return strings.TrimRight(lib.DefaultEnv(key, def), "/")
		}
		liveCfg = LiveConfig{
			APIURL:         trim("LIVE_MEDIAMTX_API_URL", "http://127.0.0.1:9997"),
			PlaybackAPIURL: trim("LIVE_MEDIAMTX_PLAYBACK_URL", "http://127.0.0.1:9996"),
			WebRTCURL:      trim("LIVE_WEBRTC_URL", "http://127.0.0.1:8889"),
			HLSURL:         trim("LIVE_HLS_URL", "http://127.0.0.1:8888"),
			PlaybackURL:    trim("LIVE_PLAYBACK_URL", "http://127.0.0.1:9996"),
			RTMPURL:        trim("LIVE_RTMP_URL", "rtmp://127.0.0.1:1935"),
			SRTURL:         trim("LIVE_SRT_URL", "srt://127.0.0.1:8890"),
			HookSecret:     lib.DefaultEnv("LIVE_HOOK_SECRET", ""),
			StreamSecret:   lib.DefaultEnv("LIVE_STREAM_SECRET", ""),
		}
	})
	return liveCfg
}
