package index

import (
	"context"
	"errors"

	"github.com/gnacho/ocapps/internal/common/webdav"
)

// FolderExists reports whether a folder exists inside a space, telling that
// apart from not being able to ask: a missing folder comes back as (false,
// nil) and anything else as an error. The distinction is the whole point -
// storing a scan root because the server happened to be down would be a
// setting the user believes was verified.
//
// It goes through resolveHref so that the existence check and the scan agree
// on which URL a root means. Building that href twice is exactly where a bug
// would be invisible: the settings screen would confirm a folder the scanner
// then fails to find.
func FolderExists(ctx context.Context, c *webdav.Client, webdavURL, root string) (bool, error) {
	href, err := resolveHref(webdavURL, root)
	if err != nil {
		return false, err
	}
	if _, err := c.Propfind(ctx, href, 0); err != nil {
		if errors.Is(err, webdav.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// ScanPrefix is the path prefix every asset of a space gets when the scan
// walks it with this root. It is exported so that the caller that retires the
// leftovers of a previous root derives the prefixes from the same function the
// scan uses; two independent implementations of this string would differ
// exactly once, in production.
func ScanPrefix(webdavURL, root string) string { return scanPrefix(webdavURL, root) }
