//revive:disable:package-comments
package build

// Spec is the specification for holding build data
type Spec struct {
	Pipeline []byte
	Services []byte
}
