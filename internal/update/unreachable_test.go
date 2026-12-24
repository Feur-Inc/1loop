// SPDX-License-Identifier: MPL-2.0

package update

import (
	"errors"
	"net"
	"net/url"
	"testing"
)

// Without a network, the user reads what to do rather than a lookup's log.
func TestUnreachable(t *testing.T) {
	offline := &url.Error{Op: "Get", URL: ManifestURL, Err: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "x"}}}
	if got := unreachable(offline).Error(); got != "Cannot reach the release page. Check your internet connection." {
		t.Errorf("offline: %q", got)
	}
	other := &url.Error{Op: "Get", URL: ManifestURL, Err: errors.New("certificate has expired")}
	if got := unreachable(other).Error(); got != "Cannot reach the release page: certificate has expired" {
		t.Errorf("other: %q", got)
	}
}
