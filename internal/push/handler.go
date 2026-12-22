//revive:disable:package-comments
package push

import (
	"context"
)

// Handler declares what handles push events
type Handler func(context.Context, *Event) error
