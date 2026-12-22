//revive:disable:package-comments
package installation

import "context"

// Action is an action to take when an installation event occurs
type Action func(context.Context, int64) error
