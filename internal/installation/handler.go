//revive:disable:package-comments
package installation

import "context"

// Handler declares a handler that handles installation events
type Handler func(context.Context, Event) error
