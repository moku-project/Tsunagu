package download

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/outbound"
	"tsunagu/backend/internal/sandbox"
)

func (m *Manager) downloadAnime(ctx context.Context, jobID int64, client *sandbox.Client, dctx sqlcgen.GetChapterDownloadContextRow) error {
	stream, err := client.GetVideoStream(ctx, dctx.ExtensionPackageName, dctx.SourceEntryID, dctx.SourceChapterID)
	if err != nil {
		return fmt.Errorf("fetching video stream: %w", err)
	}
	streamURL := stream.GetStreamUrl()
	if streamURL == "" {
		return fmt.Errorf("source returned no video stream")
	}

	chapterDir := m.buildChapterDir(dctx)
	stage, err := newStage(chapterDir)
	if err != nil {
		return err
	}
	outputPath := filepath.Join(stage, "episode.mp4")
	finalPath := filepath.Join(chapterDir, "episode.mp4")

	if err := m.q.UpdateDownloadProgress(ctx, sqlcgen.UpdateDownloadProgressParams{
		Status:   "downloading",
		Progress: 0.1,
		ID:       jobID,
	}); err != nil {
		log.Printf("download: progress update failed for job %d: %v", jobID, err)
	}

	if m.videoEngine != nil {
		if err := m.downloadWithEngine(ctx, jobID, streamURL, stream.GetHeaders(), outputPath); err != nil {
			return err
		}
		if err := commitStage(stage, chapterDir); err != nil {
			return err
		}
		return m.finishAnime(ctx, jobID, dctx, streamURL, finalPath)
	}

	inputArgs := []string{"-y"}

	{
		sb := strings.Builder{}
		sb.WriteString("Accept-Encoding: identity\r\n")
		for k, v := range stream.GetHeaders() {
			switch strings.ToLower(k) {
			case "user-agent":
				inputArgs = append(inputArgs, "-user_agent", v)
			case "referer", "referrer":
				inputArgs = append(inputArgs, "-referer", v)
			case "accept-encoding":
			default:
				sb.WriteString(k)
				sb.WriteString(": ")
				sb.WriteString(v)
				sb.WriteString("\r\n")
			}
		}
		inputArgs = append(inputArgs, "-headers", sb.String())
	}

	if strings.Contains(streamURL, ".m3u8") || strings.Contains(streamURL, "/m3u8?") {
		inputArgs = append(inputArgs,
			"-protocol_whitelist", "file,http,https,tcp,tls,crypto,data",
			"-allowed_extensions", "ALL",
			"-allowed_segment_extensions", "ALL",
		)
	}

	inputArgs = append(inputArgs,
		"-reconnect", "1",
		"-reconnect_streamed", "1",
		"-reconnect_delay_max", "5",
		"-reconnect_on_network_error", "1",
		"-analyzeduration", "20M",
		"-probesize", "20M",
		"-fflags", "+genpts+igndts+discardcorrupt",
		"-err_detect", "ignore_err",
	)
	// Microseconds; without it a stalled connection blocks ffmpeg forever.
	inputArgs = append(inputArgs, "-rw_timeout", strconv.FormatInt(int64(outbound.IdleRead/time.Microsecond), 10))
	inputArgs = append(inputArgs, "-i", streamURL)

	if debugPath := os.Getenv("TSUNAGU_DEBUG_ANIME_M3U8"); debugPath != "" {
		if resp, dErr := outbound.Client.Get(streamURL); dErr == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			_ = os.WriteFile(debugPath, body, 0o644)
			log.Printf("download: wrote debug m3u8 (%d bytes, status %d) to %s", len(body), resp.StatusCode, debugPath)
		} else {
			log.Printf("download: debug m3u8 fetch failed: %v", dErr)
		}
	}

	progressPath := outputPath + ".progress"

	passes := [][]string{
		{"-map", "0:v:0?", "-map", "0:a:0?", "-c", "copy", "-bsf:a", "aac_adtstoasc", "-movflags", "+faststart", outputPath},
		{"-map", "0:v:0?", "-map", "0:a:0?", "-c:v", "libx264", "-preset", "veryfast", "-crf", "21", "-c:a", "aac", "-b:a", "160k", "-movflags", "+faststart", outputPath},
	}

	var lastErr error
	var lastOut string
	for i, out := range passes {
		full := append([]string{"-progress", progressPath, "-nostats"}, inputArgs...)
		full = append(full, out...)

		cmd := exec.CommandContext(ctx, "ffmpeg", full...)
		stderr := &ffmpegStderr{}
		cmd.Stderr = stderr

		stopProgress := make(chan struct{})
		go m.watchFfmpegProgress(jobID, progressPath, stderr.DurationMs, stopProgress)

		lastErr = cmd.Run()
		close(stopProgress)
		_ = os.Remove(progressPath)

		if lastErr == nil {
			if fi, statErr := os.Stat(outputPath); statErr == nil && fi.Size() > 0 {
				break
			}
			lastErr = fmt.Errorf("ffmpeg reported success but produced no output")
		}
		lastOut = truncateForError(stderr.String())
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if i == 0 {
			log.Printf("download: job %d stream-copy failed, retrying with transcode", jobID)
			_ = os.Remove(outputPath)
		}
	}
	err = lastErr

	if err != nil {
		if segErr := m.muxViaSegments(ctx, jobID, streamURL, stream.GetHeaders(), outputPath); segErr != nil {
			return fmt.Errorf("ffmpeg failed: %w (output: %s); segment fallback: %v", err, lastOut, segErr)
		}
	}

	if _, err := os.Stat(outputPath); err != nil {
		return fmt.Errorf("ffmpeg reported success but output file missing: %w", err)
	}
	if err := commitStage(stage, chapterDir); err != nil {
		return err
	}
	return m.finishAnime(ctx, jobID, dctx, streamURL, finalPath)
}

// finishAnime records a downloaded episode so playback serves the local file.
func (m *Manager) finishAnime(ctx context.Context, jobID int64, dctx sqlcgen.GetChapterDownloadContextRow, streamURL, outputPath string) error {
	if err := m.q.UpsertAnimeEpisodeStream(ctx, sqlcgen.UpsertAnimeEpisodeStreamParams{
		ChapterID: dctx.ChapterID,
		StreamUrl: sql.NullString{String: streamURL, Valid: true},
		LocalPath: sql.NullString{String: outputPath, Valid: true},
	}); err != nil {
		return fmt.Errorf("recording episode stream: %w", err)
	}

	return m.q.UpdateDownloadProgress(ctx, sqlcgen.UpdateDownloadProgressParams{
		Status:   "downloading",
		Progress: 1,
		ID:       jobID,
	})
}

func (m *Manager) muxViaSegments(ctx context.Context, jobID int64, playlistURL string, headers map[string]string, outputPath string) error {
	setHdrs := func(req *http.Request) {
		req.Header.Set("Accept", "*/*")
		req.Header.Set("Accept-Encoding", "identity")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, playlistURL, nil)
	if err != nil {
		return err
	}
	setHdrs(req)
	resp, err := outbound.Client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch playlist: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("playlist HTTP %d", resp.StatusCode)
	}

	base, _ := url.Parse(playlistURL)
	var segs []string
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.ContainsRune(line, '�') {
			return fmt.Errorf("playlist looks corrupted (binary/compressed response not decoded)")
		}
		if u, uErr := url.Parse(line); uErr == nil {
			segs = append(segs, base.ResolveReference(u).String())
		}
	}
	if len(segs) == 0 {
		return fmt.Errorf("no segments in playlist")
	}

	dir := filepath.Dir(outputPath)
	rawPath := filepath.Join(dir, "raw.ts")
	raw, err := os.Create(rawPath)
	if err != nil {
		return err
	}
	defer os.Remove(rawPath)

	for i, seg := range segs {
		if ctx.Err() != nil {
			raw.Close()
			return ctx.Err()
		}
		sreq, rErr := http.NewRequestWithContext(ctx, http.MethodGet, seg, nil)
		if rErr != nil {
			raw.Close()
			return rErr
		}
		setHdrs(sreq)
		sresp, sErr := outbound.Client.Do(sreq)
		if sErr != nil {
			raw.Close()
			return fmt.Errorf("segment %d: %w", i, sErr)
		}
		if sresp.StatusCode != http.StatusOK {
			sresp.Body.Close()
			raw.Close()
			return fmt.Errorf("segment %d: HTTP %d", i, sresp.StatusCode)
		}
		_, cErr := io.Copy(raw, sresp.Body)
		sresp.Body.Close()
		if cErr != nil {
			raw.Close()
			return fmt.Errorf("segment %d write: %w", i, cErr)
		}
		if (i+1)%10 == 0 || i+1 == len(segs) {
			_ = m.q.UpdateDownloadProgress(ctx, sqlcgen.UpdateDownloadProgressParams{
				Status:   "downloading",
				Progress: 0.1 + 0.7*float64(i+1)/float64(len(segs)),
				ID:       jobID,
			})
		}
	}
	if err := raw.Close(); err != nil {
		return err
	}

	common := []string{
		"-y",
		"-analyzeduration", "40M", "-probesize", "40M",
		"-fflags", "+genpts+igndts+discardcorrupt", "-err_detect", "ignore_err",
		"-i", rawPath,
	}
	for _, out := range [][]string{
		{"-c", "copy", "-bsf:a", "aac_adtstoasc", "-movflags", "+faststart", outputPath},
		{"-c:v", "libx264", "-preset", "veryfast", "-crf", "21", "-c:a", "aac", "-b:a", "160k", "-movflags", "+faststart", outputPath},
	} {
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, "ffmpeg", append(append([]string{}, common...), out...)...)
		cmd.Stderr = &stderr
		if runErr := cmd.Run(); runErr == nil {
			if fi, sErr := os.Stat(outputPath); sErr == nil && fi.Size() > 0 {
				return nil
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = os.Remove(outputPath)
	}
	return fmt.Errorf("ffmpeg could not mux %d concatenated segments", len(segs))
}

func truncateForError(s string) string {
	const max = 500
	if len(s) <= max {
		return s
	}
	return s[len(s)-max:]
}

func (m *Manager) watchFfmpegProgress(jobID int64, progressPath string, durationMs func() int64, stop <-chan struct{}) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	ctx := context.Background()

	var lastSize int64
	var lastSampleAt time.Time

	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			totalSize, outTimeUs := readFfmpegProgressFile(progressPath)
			if totalSize == 0 && outTimeUs == 0 {
				continue
			}

			var bytesPerSec float64
			now := time.Now()
			if !lastSampleAt.IsZero() && totalSize > lastSize {
				if elapsed := now.Sub(lastSampleAt).Seconds(); elapsed > 0 {
					bytesPerSec = float64(totalSize-lastSize) / elapsed
				}
			}
			lastSize = totalSize
			lastSampleAt = now

			progress := ffmpegProgress(outTimeUs, durationMs(), totalSize)
			if err := m.q.UpdateDownloadStats(ctx, sqlcgen.UpdateDownloadStatsParams{
				Status:          "downloading",
				Progress:        progress,
				DownloadedBytes: sql.NullInt64{Int64: totalSize, Valid: totalSize > 0},
				BytesPerSec:     sql.NullFloat64{Float64: bytesPerSec, Valid: bytesPerSec > 0},
				ID:              jobID,
			}); err != nil {
				log.Printf("download: progress update failed for job %d: %v", jobID, err)
			}
		}
	}
}

func readFfmpegProgressFile(path string) (totalSize int64, outTimeUs int64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "total_size="):
			v := strings.TrimPrefix(line, "total_size=")
			if n, err := parseInt64(v); err == nil {
				totalSize = n
			}
		case strings.HasPrefix(line, "out_time_ms="): // microseconds, despite the name
			v := strings.TrimPrefix(line, "out_time_ms=")
			if n, err := parseInt64(v); err == nil {
				outTimeUs = n
			}
		}
	}
	return totalSize, outTimeUs
}

func parseInt64(s string) (int64, error) {
	var n int64
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}
