package sftp_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"refity/backend/internal/driver/sftp"
	"refity/backend/internal/driver/sftp/sftptest"
)

// Several uploads into a folder that does not exist yet all try to create it.
func TestConcurrentUploadsIntoNewFolder(t *testing.T) {
	srv := sftptest.New(t)
	drv := srv.PoolWith(t, sftp.PoolOptions{Size: 4})
	srv.SetLatency(5 * time.Millisecond)
	src := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for round := range 10 {
		var wg sync.WaitGroup
		for i := range 3 {
			wg.Go(func() {
				if err := drv.UploadFile(context.Background(), src, fmt.Sprintf("registry/g%d/app/blobs/%d", round, i), "t", false); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
}
