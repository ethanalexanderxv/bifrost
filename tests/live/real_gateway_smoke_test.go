package live

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Short, explicitly requested real sessions. Fixtures are generated before the key is
// made available: speech and camera encoding happen at the simulated client, never at
// the gateway. No backend tools or recordings are needed.
// 中文：短时真实测试。客户端在 Key 注入前准备音频及画面；网关只转发媒体，不转码。
const smokeFixtureEnv = "LIVE_SMOKE_FIXTURES"

type smokeFixtures struct {
	voicePCM  []byte
	voiceOpus [][]byte
	colorOpus [][]byte
	red       []byte
	blue      []byte
}

func loadSmokeFixtures(t *testing.T) smokeFixtures {
	t.Helper()
	dir := os.Getenv(smokeFixtureEnv)
	if dir == "" {
		t.Skip("explicit smoke fixtures are not configured")
	}
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		require.NotEmpty(t, data, name)
		return data
	}
	return smokeFixtures{
		voicePCM:  read("voice.pcm"),
		voiceOpus: smokeOpusPackets(t, read("voice.ogg")),
		colorOpus: smokeOpusPackets(t, read("color.ogg")),
		red:       read("red.h264"),
		blue:      read("blue.h264"),
	}
}

// smokeOpusPackets reads the Ogg lacing table, including packets crossing pages,
// and skips the two metadata packets. Fixtures contain one Opus stream, 20 ms per
// audio packet. 中文：按 Ogg 分段表还原原始 Opus 包，不重新编码。
func smokeOpusPackets(t *testing.T, data []byte) [][]byte {
	t.Helper()
	var packets [][]byte
	var packet []byte
	for len(data) > 0 {
		require.GreaterOrEqual(t, len(data), 27, "Ogg page header")
		require.Equal(t, "OggS", string(data[:4]))
		segments := int(data[26])
		require.GreaterOrEqual(t, len(data), 27+segments, "Ogg lacing table")
		pos := 27 + segments
		for _, size := range data[27:pos] {
			end := pos + int(size)
			require.GreaterOrEqual(t, len(data), end, "Ogg packet payload")
			packet = append(packet, data[pos:end]...)
			pos = end
			if size < 255 {
				if !bytes.HasPrefix(packet, []byte("OpusHead")) && !bytes.HasPrefix(packet, []byte("OpusTags")) {
					require.NotEmpty(t, packet)
					packets = append(packets, packet)
				}
				packet = nil
			}
		}
		data = data[pos:]
	}
	require.Empty(t, packet, "complete Ogg stream")
	require.NotEmpty(t, packets)
	return packets
}

func newSmokePacketizer() rtp.Packetizer {
	return rtp.NewPacketizer(1200, 96, 1, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)
}

// TestLiveSmokeFixtures is run without a provider key. Besides compiling the test,
// it checks the PCM/Opus inputs and H.264 RTP packetization before any paid session.
// 中文：在无 Key 的准备步骤先验证媒体文件和封包，避免因测试素材损坏而浪费调用费用。
func TestLiveSmokeFixtures(t *testing.T) {
	f := loadSmokeFixtures(t)
	require.Greater(t, len(f.voicePCM), 24000)
	require.Zero(t, len(f.voicePCM)%2)
	require.Greater(t, len(f.voiceOpus), 20)
	require.Greater(t, len(f.colorOpus), 20)
	for _, frame := range [][]byte{f.red, f.blue} {
		packets := newSmokePacketizer().Packetize(frame, 18000)
		require.NotEmpty(t, packets)
		require.True(t, packets[len(packets)-1].Marker)
	}
	require.NotEqual(t, f.red, f.blue)
}

func openSmokeSession(t *testing.T, tr transport, model string, camera *webrtc.TrackLocalStaticRTP) *liveClient {
	t.Helper()
	session := realSession(t, tr, "", map[string]any{
		"instructions": "Wait for the caller to speak. Answer their simple questions briefly in English. Do not delegate or use tools.",
		"delegation":   map[string]any{"type": "client"},
	})
	session["model"] = model
	opts := realOptions(tr, session)
	opts.camera = camera
	return openLive(t, tr, opts)
}

// smokeAnswer verifies content from the actual model, rather than merely testing a
// successful connection. It also verifies real downstream media for each transport.
// 中文：语音识别与模型回复必须正确，且下游必须实际收到音频数据。
func smokeAnswer(t *testing.T, c *liveClient, tr transport, seen int, audioBefore uint64, expected string) {
	t.Helper()
	const output = "session.output_transcript.delta"
	c.WaitQuietSince(20*time.Second, 2*time.Second, output, seen)
	frames := c.Frames(output)
	require.Greater(t, len(frames), seen)
	var transcript strings.Builder
	for _, frame := range frames[seen:] {
		transcript.WriteString(frame.Get("delta").Str)
	}
	answer := strings.ToLower(strings.TrimSpace(transcript.String()))
	t.Logf("model answer: %q", answer)
	require.Contains(t, answer, expected)
	if tr == webrtcTransport {
		require.Eventually(t, func() bool { return c.receivedAudio.Load() > audioBefore }, 3*time.Second, 20*time.Millisecond, "no downstream audio RTP")
	} else {
		require.Eventually(t, func() bool {
			return uint64(len(c.Frames("session.output_audio.delta"))) > audioBefore
		}, 3*time.Second, 20*time.Millisecond, "no downstream audio delta")
		require.NotEmpty(t, c.Frames("session.output_audio.delta")[audioBefore].Get("delta").Str)
	}
}

func closeSmokeSession(t *testing.T, c *liveClient) {
	t.Helper()
	c.Send("{\"type\":\"session.close\"}")
	closed := c.WaitWithin(15*time.Second, "session.closed")
	usage := closed.Get("usage")
	require.True(t, usage.Exists(), "upstream final usage must reach the client")
	t.Logf("provider final usage: %s", usage.Raw)
	row := findLiveLog(t, c.ProviderSessionID)
	require.Greater(t, row.Get("token_usage.audio_seconds").Float(), 0.0)
	if seconds := usage.Get("seconds"); seconds.Exists() {
		assert.InDelta(t, seconds.Float(), row.Get("token_usage.audio_seconds").Float(), 0.01, "gateway and provider session seconds")
	}
	for _, field := range []string{"active_seconds", "paused_seconds", "video_seconds"} {
		if value := usage.Get(field); value.Exists() {
			assert.InDelta(t, value.Float(), row.Get("live_session.usage."+field).Float(), 0.01, field)
		}
	}
}

// TestLiveRealSmokeVersions opens exactly one short session per model/transport.
// A simple spoken prompt is answered without an expensive backend or external tool.
// 中文：三代模型各测试两种传输，不并行、不重试、不使用后台模型。
func TestLiveRealSmokeVersions(t *testing.T) {
	requireReal(t)
	f := loadSmokeFixtures(t)
	for _, model := range []string{"gpt-live-1", "gpt-live-1.1", "gpt-live-1.2"} {
		t.Run(model, func(t *testing.T) {
			for _, tr := range transports {
				t.Run(string(tr), func(t *testing.T) {
					c := openSmokeSession(t, tr, model, nil)
					defer c.Close()
					seen := len(c.Frames("session.output_transcript.delta"))
					audioBefore := c.receivedAudio.Load()
					if tr == webrtcTransport {
						c.SpeakOpus(f.voiceOpus)
					} else {
						audioBefore = uint64(len(c.Frames("session.output_audio.delta")))
						c.SpeakPCM(f.voicePCM)
					}
					smokeAnswer(t, c, tr, seen, audioBefore, "pineapple")
					if model == "gpt-live-1.2" {
						c.Send("{\"type\":\"session.update\",\"event_id\":\"smoke_invalid_model\",\"session\":{\"model\":\"gpt-live-1\"}}")
						frame := c.WaitWithin(10*time.Second, "error")
						require.NotEmpty(t, frame.Get("error.type").Str)
						require.Contains(t, errorMessage(frame), "session.model")
						t.Logf("provider rejected model change: type=%s code=%s", frame.Get("error.type").Str, frame.Get("error.code").Str)
					}
					closeSmokeSession(t, c)
				})
			}
		})
	}
}

// startSmokeCamera sends one independent H.264 frame five times per second. The
// caller reuses the same packetizer when sharing resumes so RTP remains continuous.
// 中文：客户端模拟摄像头，暂停时停止 RTP，恢复使用原时钟和序列号；不重建会话。
func startSmokeCamera(t *testing.T, camera *webrtc.TrackLocalStaticRTP, packetizer rtp.Packetizer, frame []byte) func() {
	t.Helper()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				for _, packet := range packetizer.Packetize(frame, 18000) {
					if err := camera.WriteRTP(packet); err != nil {
						t.Errorf("camera RTP: %v", err)
						return
					}
				}
			}
		}
	}()
	var once sync.Once
	end := func() { once.Do(func() { close(stop); <-done }) }
	t.Cleanup(end)
	return end
}

// TestLiveRealSmokeVideo checks actual visual understanding twice with different
// frames and the same connection. The prompt contains no color name; there is no
// side channel containing the expected answer. 中文：不仅确认 RTP 到达，还要求模型
// 在同一会话中正确识别暂停共享前后的两种颜色，防止把连通性误当成视觉能力。
func TestLiveRealSmokeVideo(t *testing.T) {
	requireReal(t)
	f := loadSmokeFixtures(t)
	camera, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeH264,
		ClockRate:   90000,
		SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
	}, "camera", "live-smoke")
	require.NoError(t, err)
	c := openSmokeSession(t, webrtcTransport, "gpt-live-1.2", camera)
	defer c.Close()
	packetizer := newSmokePacketizer()
	for _, step := range []struct {
		color string
		frame []byte
	}{{"red", f.red}, {"blue", f.blue}} {
		t.Logf("sharing a synthetic %s frame", step.color)
		stop := startSmokeCamera(t, camera, packetizer, step.frame)
		time.Sleep(2 * time.Second)
		seen := len(c.Frames("session.output_transcript.delta"))
		before := c.receivedAudio.Load()
		c.SpeakOpus(f.colorOpus)
		smokeAnswer(t, c, webrtcTransport, seen, before, step.color)
		stop()
		time.Sleep(time.Second)
	}
	closeSmokeSession(t, c)
}
