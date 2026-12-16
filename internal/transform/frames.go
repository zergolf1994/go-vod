package transform

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

type decodedFrame struct {
	PTS, Duration, Size int64
	TimeNum, TimeDen    int64
}
type frameEvent struct {
	frame *decodedFrame
	data  []byte
	err   error
}

// frames consumes raw packets on stdout and framehash timing/length records on
// stderr from the SAME process. This preserves decoded frame boundaries (VFR
// video and codec-sized audio packets), unlike a fixed-size PCM window reader.
func (b *Backend) frames(ctx context.Context, args []string, maxFrame int64, consume func(decodedFrame, []byte) error) error {
	parentContext := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := b.command(ctx, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	events := make(chan frameEvent, 32)
	var diagnostic cappedLog
	diagnostic.max = 8192
	var workers sync.WaitGroup
	workers.Add(2)
	send := func(e frameEvent) bool {
		select {
		case events <- e:
			return true
		case <-ctx.Done():
			return false
		}
	}
	go func() {
		defer workers.Done()
		for {
			buf := make([]byte, 32<<10)
			n, e := stdout.Read(buf)
			if n > 0 && !send(frameEvent{data: buf[:n]}) {
				return
			}
			if e != nil {
				if e != io.EOF {
					send(frameEvent{err: e})
				}
				return
			}
		}
	}()
	go func() {
		defer workers.Done()
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 4096), 64<<10)
		num, den := int64(1), int64(1)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "#tb ") {
				parts := strings.SplitN(line, ":", 2)
				if len(parts) == 2 {
					fraction := strings.Split(strings.TrimSpace(parts[1]), "/")
					if len(fraction) == 2 {
						n, e1 := strconv.ParseInt(fraction[0], 10, 64)
						d, e2 := strconv.ParseInt(fraction[1], 10, 64)
						if e1 == nil && e2 == nil && n > 0 && d > 0 {
							num, den = n, d
						}
					}
				}
				continue
			}
			if strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.Split(line, ",")
			if len(parts) < 6 {
				_, _ = diagnostic.Write([]byte(line + "\n"))
				continue
			}
			pts, e1 := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
			duration, e2 := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
			size, e3 := strconv.ParseInt(strings.TrimSpace(parts[4]), 10, 64)
			if e1 != nil || e2 != nil || e3 != nil || size < 0 || size > maxFrame {
				if !send(frameEvent{err: fmt.Errorf("%w: malformed decoded-frame record", ErrLimit)}) {
					return
				}
				continue
			}
			if !send(frameEvent{frame: &decodedFrame{PTS: pts, Duration: duration, Size: size, TimeNum: num, TimeDen: den}}) {
				return
			}
		}
		if err := scanner.Err(); err != nil {
			send(frameEvent{err: err})
		}
	}()
	go func() { workers.Wait(); close(events) }()
	var processErr error
	var raw []byte
	var pending []decodedFrame
	for event := range events {
		if processErr != nil {
			continue
		}
		if event.err != nil {
			processErr = event.err
			cancel()
			continue
		}
		if event.frame != nil {
			pending = append(pending, *event.frame)
		}
		raw = append(raw, event.data...)
		for len(pending) > 0 && int64(len(raw)) >= pending[0].Size {
			f := pending[0]
			if err := consume(f, raw[:f.Size]); err != nil {
				processErr = err
				cancel()
				break
			}
			raw = raw[f.Size:]
			pending = pending[1:]
		}
		if len(raw) > 64<<20 || len(pending) > 65536 {
			processErr = ErrLimit
			cancel()
		}
	}
	// Drain after the final hash record, rejecting unpaired output. This also
	// lets the child exit before Wait closes its pipes.
	if processErr == nil && (len(raw) != 0 || len(pending) != 0) {
		processErr = fmt.Errorf("decoded output and frame records differ")
		cancel()
	}
	waitErr := cmd.Wait()
	if parentContext.Err() != nil {
		return parentContext.Err()
	}
	if processErr != nil {
		return processErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil {
		return fmt.Errorf("FFmpeg decode: %w: %s", waitErr, diagnostic.String())
	}
	return nil
}
