package hostrouter

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	componentProgressEvery = 15 * time.Second
	componentProgressStall = 90 * time.Second
	componentProgressProbe = 5 * time.Second
)

var errComponentUploadStalled = errors.New("remote component upload made no observable progress for 90 seconds")

// A stage sample measures actual remote metadata, not how much of the local
// file scp has read. A preexisting partial file can retain its old length while
// overwritten, so size alone must never be interpreted as verified bytes.
type componentStageSample struct {
	exists        bool
	bytes, blocks int64
	modified      string
}

func parseComponentStageSample(out string) (componentStageSample, error) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "CODEBAY_STAGE MISSING" {
			return componentStageSample{}, nil
		}
		fields := strings.SplitN(line, " ", 4)
		if len(fields) != 4 || fields[0] != "CODEBAY_STAGE" {
			continue
		}
		size, e := strconv.ParseInt(fields[1], 10, 64)
		blocks, e2 := strconv.ParseInt(fields[2], 10, 64)
		if e != nil || e2 != nil || size < 0 || blocks < 0 || fields[3] == "" {
			return componentStageSample{}, errors.New("invalid remote stage metadata")
		}
		return componentStageSample{true, size, blocks, fields[3]}, nil
	}
	return componentStageSample{}, errors.New("remote stage metadata missing")
}

// The existing authenticated control master is required by sshArgs:
// ProxyCommand=false prevents a progress poll from opening another SSH login.
func (r *Router) componentStageSample(ctx context.Context, host string, cfg sshConfig, stage string) (componentStageSample, error) {
	ctx, cancel := context.WithTimeout(ctx, componentProgressProbe)
	defer cancel()
	p := shellQuote(stage)
	script := fmt.Sprintf(`if [ -f %[1]s ]; then stat -c 'CODEBAY_STAGE %%s %%b %%y' -- %[1]s || exit $?; else echo 'CODEBAY_STAGE MISSING'; fi; echo CODEBAY_STAGE_DONE`, p)
	output, e := r.sshOutputUntil(ctx, host, cfg, script, "CODEBAY_STAGE_DONE")
	if e != nil {
		return componentStageSample{}, e
	}
	return parseComponentStageSample(output)
}

// Monitor one transfer, not retries. A successful consecutive observation
// window is required to infer stalling. Failed polls reset that window; after
// three failures monitoring stops completely. The caller's absolute deadline
// is always authoritative, independent of reported progress.
func monitorComponentUpload(ctx context.Context, every, stall time.Duration, transfer func(context.Context) error, sample func(context.Context) (componentStageSample, error), progress func(componentStageSample)) error {
	var last componentStageSample
	known := false
	last, e := sample(ctx)
	if e == nil {
		known = true
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- transfer(runCtx) }()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	ticks := ticker.C
	lastChange := time.Now()
	failures := 0
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			cancel()
			<-done
			return ctx.Err()
		case <-ticks:
			observed, err := sample(runCtx)
			if ctx.Err() != nil {
				cancel()
				<-done
				return ctx.Err()
			}
			if err != nil {
				known = false
				failures++
				if failures >= 3 {
					ticks = nil
					ticker.Stop()
				}
				continue
			}
			failures = 0
			if !known || observed != last {
				known = true
				last = observed
				lastChange = time.Now()
				if progress != nil {
					progress(observed)
				}
			} else if time.Since(lastChange) >= stall {
				// If scp already completed, observe its outcome instead of racing a
				// successful exit with the inactivity timer.
				select {
				case err := <-done:
					return err
				default:
				}
				cancel()
				<-done
				return errComponentUploadStalled
			}
		}
	}
}

var errRemoteUpgradeBlocked = errors.New("remote daemon upgrade blocked")
