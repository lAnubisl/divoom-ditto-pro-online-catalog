package playback

import "divoom-gallery-client/internal/rotation"

type Runner interface {
	Changed(event rotation.Change)
}
