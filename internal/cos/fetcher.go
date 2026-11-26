package cos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html/charset"
)

const (
	defaultUserAgent = "CosMoeLinkBot/1.0 (+https://cos.moelink.site; event calendar aggregator)"
	maxBodyBytes     = 5 << 20
	maxFetchAttempts = 3
)

var errBlockedAddress = errors.New("target address is not allowed")

// Fetcher 负责礼貌地下载页面：固定 User-Agent、超时、指数退避重试，
// 并默认拒绝连接内网 / 回环地址（含重定向后的目标），防止抓取源被用来探测内部服务。
type Fetcher struct {
	client    *http.Client
	userAgent string
	backoff   time.Duration
}

func NewFetcher(timeout time.Duration, allowPrivate bool) *Fetcher {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			addr, err := netip.ParseAddr(host)
			if err != nil || blockedAddr(addr) {
				return errBlockedAddress
			}
			return nil
		}
	}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	}
	return &Fetcher{
		client: &http.Client{
			Transport: transport,
			Timeout:   timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				return checkScheme(req.URL)
			},
		},
		userAgent: defaultUserAgent,
		backoff:   2 * time.Second,
	}
}

func blockedAddr(a netip.Addr) bool {
	a = a.Unmap()
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsMulticast() || a.IsUnspecified() || cgnat.Contains(a)
}

func checkScheme(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	return nil
}

// Fetch 下载并解码页面（自动识别 Shift_JIS / EUC-JP 等编码）。
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (*goquery.Document, *url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, err
	}
	if err := checkScheme(u); err != nil {
		return nil, nil, err
	}

	var lastErr error
	for attempt := 0; attempt < maxFetchAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(f.backoff << (attempt - 1)):
			}
		}
		doc, final, retry, err := f.fetchOnce(ctx, rawURL)
		if err == nil {
			return doc, final, nil
		}
		lastErr = err
		if !retry {
			break
		}
	}
	return nil, nil, lastErr
}

func (f *Fetcher) fetchOnce(
	ctx context.Context,
	rawURL string,
) (doc *goquery.Document, final *url.URL, retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, false, err
	}
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")
	req.Header.Set("Accept-Language", "ja,en;q=0.5")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, nil, !errors.Is(err, errBlockedAddress), err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, nil, true, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	reader, err := charset.NewReader(io.LimitReader(resp.Body, maxBodyBytes), resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, nil, false, err
	}
	doc, err = goquery.NewDocumentFromReader(reader)
	if err != nil {
		return nil, nil, true, err
	}
	return doc, resp.Request.URL, false, nil
}
