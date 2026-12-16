package source

import "context"

// OpenPool limits concurrent open/stat calls, not the number of files held.
// One request can open several clips before any of them are closed.
type OpenPool struct {
	slots chan struct{}
}

func NewOpenPool(workers int) *OpenPool {
	if workers <= 0 {
		return nil
	}
	return &OpenPool{slots: make(chan struct{}, workers)}
}

func (p *OpenPool) Open(ctx context.Context, path string) (Reader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.slots == nil {
		return OpenLocal(path)
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// A queued request can become runnable at the same time it is canceled.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := OpenLocal(path)
	if err != nil {
		return nil, err
	}
	// os.Open and Stat are synchronous. Release the handle if the caller
	// left while the filesystem was servicing the request.
	if err := ctx.Err(); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
