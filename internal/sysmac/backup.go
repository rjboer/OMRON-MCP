package sysmac

import (
	"fmt"
	"os"
	"time"
)

// rotateBackup preserves the previous .backup file before a new write. The
// stable .backup name continues to point to the newest pre-write copy while
// older recovery points remain available beside it.
func rotateBackup(path string) error {
	backup := path + ".backup"
	if _, err := os.Stat(backup); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	archive := fmt.Sprintf("%s.%s", backup, time.Now().UTC().Format("20060102T150405.000000000Z"))
	for index := 1; ; index++ {
		if _, err := os.Stat(archive); os.IsNotExist(err) {
			break
		}
		archive = fmt.Sprintf("%s.%d", archive, index)
	}
	return os.Rename(backup, archive)
}

