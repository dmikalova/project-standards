package ci

// Trackers fails if a page source names a third-party tracker host.
// It enforces the cookie and privacy standard (ADR 0012). It reads the file
// types a site serves or builds pages from, such as HTML, templ, Go, JS and
// CSS, and reports each match as file:line and the host. tools.trackers in
// mklv.config.json sets the hosts and excluded paths, and its skip turns the
// check off for a project that serves no page.
func Trackers() error {
	return shared.Trackers()
}
