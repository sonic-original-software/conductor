//revive:disable:package-comments
package installation

// Event is an installation event
type Event struct {
	Action         string
	InstallationID ID
	Account        string
}
