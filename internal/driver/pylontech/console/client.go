package console

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/sigxcpu/hasapp/internal/transport/stream"
)

// Client speaks the Pylontech RS232 console protocol (115200 8N1).
type Client struct {
	tr      stream.Port
	timeout time.Duration
	retries int
	logger  *slog.Logger

	mu sync.Mutex
}

func NewClient(tr stream.Port, timeout time.Duration, retries int, logger *slog.Logger) *Client {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	if retries < 0 {
		retries = 0
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{
		tr:      tr,
		timeout: timeout,
		retries: retries,
		logger:  logger,
	}
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tr.Close()
}

// Command sends a console command and reads until the `$$` terminator.
func (c *Client) Command(ctx context.Context, cmd string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var lastErr error
	for attempt := 0; attempt <= c.retries; attempt++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if attempt > 0 {
			c.logger.Debug("retrying Pylontech command", "cmd", cmd, "attempt", attempt+1, "prev_err", lastErr)
			_ = c.tr.Close()
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}

		resp, err := c.sendOnce(ctx, cmd)
		if err == nil {
			return resp, nil
		}
		lastErr = err
	}
	return "", fmt.Errorf("pylontech command %q failed: %w", cmd, lastErr)
}

func (c *Client) sendOnce(ctx context.Context, cmd string) (string, error) {
	if err := c.tr.Open(); err != nil {
		return "", err
	}
	_ = c.tr.FlushInput()

	if _, err := c.tr.Write([]byte(cmd + "\r")); err != nil {
		_ = c.tr.Close()
		return "", fmt.Errorf("write %q: %w", cmd, err)
	}

	deadline := time.Now().Add(c.timeout)
	buf := make([]byte, 0, 8192)
	tmp := make([]byte, 1024)

	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		rem := time.Until(deadline)
		if rem > 500*time.Millisecond {
			rem = 500 * time.Millisecond
		}
		_ = c.tr.SetReadTimeout(rem)

		n, err := c.tr.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if idx := bytes.Index(buf, []byte("$$")); idx >= 0 {
				return string(buf[:idx]), nil
			}
		}
		if err != nil {
			// Serial timeouts return n==0, err==nil on go.bug.st/serial;
			// TCP timeouts return net.Error timeout. Keep looping until overall deadline.
			if n == 0 && !isTimeoutErr(err) {
				_ = c.tr.Close()
				return "", fmt.Errorf("read %q: %w", cmd, err)
			}
		}
	}

	_ = c.tr.Close()
	return "", fmt.Errorf("timeout waiting for $$ after %s (got %d bytes)", c.timeout, len(buf))
}

func isTimeoutErr(err error) bool {
	type timeouter interface {
		Timeout() bool
	}
	if te, ok := err.(timeouter); ok && te.Timeout() {
		return true
	}
	return false
}

func (c *Client) QueryPwr(ctx context.Context) ([]PowerSummary, error) {
	raw, err := c.Command(ctx, "pwr")
	if err != nil {
		return nil, err
	}
	return ParsePwr(raw)
}

func (c *Client) QueryPwrDetail(ctx context.Context, id int) (PowerDetail, error) {
	raw, err := c.Command(ctx, fmt.Sprintf("pwr %d", id))
	if err != nil {
		return PowerDetail{}, err
	}
	return ParsePwrDetail(id, raw)
}

func (c *Client) QueryBat(ctx context.Context, id int) ([]CellInfo, error) {
	raw, err := c.Command(ctx, fmt.Sprintf("bat %d", id))
	if err != nil {
		return nil, err
	}
	return ParseBat(raw)
}

func (c *Client) QueryInfo(ctx context.Context, id int) (DeviceInfo, error) {
	cmd := "info"
	if id > 1 {
		cmd = fmt.Sprintf("info %d", id)
	}
	raw, err := c.Command(ctx, cmd)
	if err != nil {
		return DeviceInfo{}, err
	}
	return ParseInfo(raw)
}

func (c *Client) QueryStat(ctx context.Context, id int) (BatteryStats, error) {
	raw, err := c.Command(ctx, fmt.Sprintf("stat %d", id))
	if err != nil {
		return BatteryStats{}, err
	}
	return ParseStat(id, raw)
}

// SyncTime sets the Pylontech master RTC clock (`time YY MM DD hh mm ss`).
func (c *Client) SyncTime(ctx context.Context, t time.Time) error {
	cmd := fmt.Sprintf("time %02d %02d %02d %02d %02d %02d",
		t.Year()%100, int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second())
	_, err := c.Command(ctx, cmd)
	return err
}
