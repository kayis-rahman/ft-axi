package colabgpu

import (
	"context"
	"fmt"
	"time"
)

// The runtime's file service can answer 503 while the runtime itself is fine, so
// one refusal is not a reason to give up.
const uploadTries = 3

var uploadPause = 3 * time.Second

// uploadAsk puts one request on the runtime.
func (t *Tool) uploadAsk(ctx context.Context, name, file string) error {
	for try := 1; ; try++ {
		_, err := t.colab(ctx, false, "upload", "-s", name, file, "/content/ask.json")
		if err == nil {
			return nil
		}
		if try == uploadTries {
			return fmt.Errorf("the request did not reach the model: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(uploadPause):
		}
	}
}
