package source

import (
	"context"
	"errors"
	"fmt"

	"divoom-gallery-client/internal/animation"
	"divoom-gallery-client/internal/gallery"
	"divoom-gallery-client/internal/media"
)

type animationLoader struct {
	api   API
	media *media.Store
	gate  chan struct{}
}

func (a *animationLoader) load(ctx context.Context, item gallery.Item) ([]byte, error) {
	if item.ID <= 0 {
		return nil, errors.New("invalid animation ID")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case a.gate <- struct{}{}:
		defer func() { <-a.gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if data, ok := a.media.Load(ctx, item.ID); ok {
		return data, nil
	}
	raw, err := a.api.FetchItem(ctx, item)
	if err != nil {
		return nil, fmt.Errorf("download artwork: %w", err)
	}
	data, err := animation.Decode(raw)
	if err != nil {
		format := -1
		if len(raw) > 0 {
			format = int(raw[0])
		}
		return nil, fmt.Errorf("decode artwork (format=%d bytes=%d): %w", format, len(raw), err)
	}
	if err := a.media.Save(ctx, item.ID, data); err != nil {
		return nil, fmt.Errorf("save animation: %w", err)
	}
	return data, nil
}
