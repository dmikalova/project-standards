package ci

// Robots fails if a crawler policy lets crawlers fetch query URLs.
func Robots() error {
	return shared.Robots()
}
