package rotation

import "context"

// Source owns candidate selection and persists its navigation cursor.
type Source interface {
	NextAnimation(context.Context) ([]byte, error)
}
