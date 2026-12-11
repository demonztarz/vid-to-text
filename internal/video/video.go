// Package video reads frames from a video file through ffmpeg, or from a
// folder of numbered images.
package video

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/tools"
)

// Info describes a video stream.
type Info struct {
	Width, Height int
	FPS           float64
	Frames        int     // estimated
	Duration      float64 // seconds
}

// Probe reads stream information with ffprobe (or from the first image).
func Probe(ctx context.Context, path string) (Info, error) {
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		files, err := imageFiles(path)
		if err != nil {
			return Info{}, err
		}
		if len(files) == 0 {
			return Info{}, fmt.Errorf("no images in %s", path)
		}
		m, err := img.Load(files[0])
		if err != nil {
			return Info{}, err
		}
		return Info{Width: m.W, Height: m.H, FPS: 1, Frames: len(files)}, nil
	}
	out, err := tools.Run(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height,avg_frame_rate,r_frame_rate,nb_frames,duration:format=duration",
		"-of", "json", path)
	if err != nil {
		return Info{}, err
	}
	var pr struct {
		Streams []struct {
			Width, Height int
			AvgFrameRate  string `json:"avg_frame_rate"`
			RFrameRate    string `json:"r_frame_rate"`
			NbFrames      string `json:"nb_frames"`
			Duration      string `json:"duration"`
		}
		Format struct {
			Duration string `json:"duration"`
		}
	}
	if err := json.Unmarshal(out, &pr); err != nil {
		return Info{}, err
	}
	if len(pr.Streams) == 0 {
		return Info{}, fmt.Errorf("%s: no video stream", path)
	}
	s := pr.Streams[0]
	inf := Info{Width: s.Width, Height: s.Height}
	inf.FPS = rate(s.AvgFrameRate)
	if inf.FPS <= 0 {
		inf.FPS = rate(s.RFrameRate)
	}
	inf.Duration, _ = strconv.ParseFloat(s.Duration, 64)
	if inf.Duration == 0 {
		inf.Duration, _ = strconv.ParseFloat(pr.Format.Duration, 64)
	}
	inf.Frames, _ = strconv.Atoi(s.NbFrames)
	if inf.Frames == 0 {
		inf.Frames = int(inf.Duration * inf.FPS)
	}
	return inf, nil
}

func rate(s string) float64 {
	a, b, ok := strings.Cut(s, "/")
	n, _ := strconv.ParseFloat(a, 64)
	if !ok {
		return n
	}
	d, _ := strconv.ParseFloat(b, 64)
	if d == 0 {
		return 0
	}
	return n / d
}

func imageFiles(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range ents {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext == ".png" || ext == ".jpg" || ext == ".jpeg" {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(files)
	return files, nil
}

// Reader streams decoded frames.
type Reader struct {
	W, H, C int
	cmd     *exec.Cmd
	r       *bufio.Reader
	files   []string
	idx     int
	buf     []byte
	Index   int // index of the frame most recently returned
	step    int
	errOut  *tailBuffer
}

// tailBuffer keeps the last few KB of ffmpeg's messages.
type tailBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.b = append(t.b, p...)
	if len(t.b) > 4000 {
		t.b = t.b[len(t.b)-4000:]
	}
	t.mu.Unlock()
	return len(p), nil
}

// Messages returns what ffmpeg reported on its error output, if anything.
func (rd *Reader) Messages() string {
	if rd.errOut == nil {
		return ""
	}
	rd.errOut.mu.Lock()
	defer rd.errOut.mu.Unlock()
	return strings.TrimSpace(string(rd.errOut.b))
}

// Threads limits ffmpeg's decoding threads (0 = ffmpeg's choice).
var Threads int

var (
	fpsModeOnce sync.Once
	fpsModeArgs []string
)

// passthroughArgs keeps every decoded frame (no duplicates or drops).
// ffmpeg 5.1 added -fps_mode and newer versions removed -vsync, so the
// right spelling is found once by asking ffmpeg.
func passthroughArgs(ctx context.Context) []string {
	fpsModeOnce.Do(func() {
		_, err := tools.Run(ctx, "ffmpeg", "-v", "error", "-nostdin", "-f", "lavfi", "-i", "color=c=black:s=16x16:d=0.1",
			"-fps_mode", "passthrough", "-frames:v", "1", "-f", "null", "-")
		if err == nil {
			fpsModeArgs = []string{"-fps_mode", "passthrough"}
		} else {
			fpsModeArgs = []string{"-vsync", "passthrough"}
		}
	})
	return fpsModeArgs
}

// Open starts decoding. color=true gives RGB frames, otherwise gray.
// step>1 keeps only every step-th frame.
func Open(ctx context.Context, path string, color bool, step int) (*Reader, error) {
	if step < 1 {
		step = 1
	}
	c := 1
	pf := "gray"
	if color {
		c, pf = 3, "rgb24"
	}
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		files, err := imageFiles(path)
		if err != nil {
			return nil, err
		}
		inf, err := Probe(ctx, path)
		if err != nil {
			return nil, err
		}
		return &Reader{W: inf.Width, H: inf.Height, C: c, files: files, Index: -1, step: step}, nil
	}
	inf, err := Probe(ctx, path)
	if err != nil {
		return nil, err
	}
	args := []string{"-v", "error", "-nostdin"}
	if Threads > 0 {
		args = append(args, "-threads", strconv.Itoa(Threads))
	}
	args = append(args, "-i", path, "-map", "0:v:0")
	args = append(args, passthroughArgs(ctx)...)
	args = append(args, "-f", "rawvideo", "-pix_fmt", pf, "-")
	cmd, err := tools.Command(ctx, "ffmpeg", args...)
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	tail := &tailBuffer{}
	cmd.Stderr = tail
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Reader{W: inf.Width, H: inf.Height, C: c, cmd: cmd, r: bufio.NewReaderSize(out, 1<<22),
		buf: make([]byte, inf.Width*inf.Height*c), Index: -1, step: step, errOut: tail}, nil
}

// Next returns the next frame, or io.EOF.
func (rd *Reader) Next() (*img.Img, error) {
	for {
		m, err := rd.next1()
		if err != nil {
			return nil, err
		}
		if rd.Index%rd.step == 0 {
			return m, nil
		}
	}
}

func (rd *Reader) next1() (*img.Img, error) {
	if rd.files != nil {
		if rd.idx >= len(rd.files) {
			return nil, io.EOF
		}
		m, err := img.Load(rd.files[rd.idx])
		rd.idx++
		rd.Index++
		if err != nil {
			return nil, err
		}
		if rd.C == 3 {
			m = m.ToRGB()
		} else {
			m = m.Gray()
		}
		if m.W != rd.W || m.H != rd.H {
			m = m.Resize(rd.W, rd.H)
		}
		return m, nil
	}
	if _, err := io.ReadFull(rd.r, rd.buf); err != nil {
		if err == io.ErrUnexpectedEOF {
			err = io.EOF
		}
		return nil, err
	}
	rd.Index++
	m := img.New(rd.W, rd.H, rd.C)
	for i, b := range rd.buf {
		m.Pix[i] = float32(b)
	}
	return m, nil
}

// Close stops the decoder.
func (rd *Reader) Close() {
	if rd.cmd != nil && rd.cmd.Process != nil {
		rd.cmd.Process.Kill()
		rd.cmd.Wait()
	}
}
