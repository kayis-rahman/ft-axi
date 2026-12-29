package colabgpu

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// The runtime's file service can answer 503 while the runtime itself is fine, so
// one refusal is not a reason to give up.
const uploadTries = 3

var uploadPause = 3 * time.Second

// The colab CLI sends a file as one base64 request, and its HTTP library allows
// 30 s to write the whole body, so a large file fails on an ordinary uplink. A
// part this size needs about 7 Mbit/s.
var uploadPartBytes int64 = 20e6

// uploadInParts puts local on the runtime as remote.part-0000, -0001 and so on,
// which the runtime joins in name order.
func (t *Tool) uploadInParts(ctx context.Context, name, local, remote string) error {
	in, err := os.Open(local)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	part := local + ".part"
	defer os.Remove(part)
	parts := (info.Size() + uploadPartBytes - 1) / uploadPartBytes
	for i := range parts {
		if err := writePart(part, io.LimitReader(in, uploadPartBytes)); err != nil {
			return err
		}
		if parts > 1 {
			t.logf("sending part %d of %d", i+1, parts)
		}
		if err := t.upload(ctx, name, part, fmt.Sprintf("%s.part-%04d", remote, i)); err != nil {
			return err
		}
	}
	return nil
}

func writePart(path string, from io.Reader) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, from)
	return errors.Join(err, out.Close())
}

// uploadAsk puts one request on the runtime.
func (t *Tool) uploadAsk(ctx context.Context, name, file string) error {
	if err := t.upload(ctx, name, file, "/content/ask.json"); err != nil {
		return fmt.Errorf("the request did not reach the model: %w", err)
	}
	return nil
}

func (t *Tool) upload(ctx context.Context, name, local, remote string) error {
	for try := 1; ; try++ {
		_, err := t.colab(ctx, false, "upload", "-s", name, local, remote)
		if err == nil || try == uploadTries {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(uploadPause):
		}
	}
}
