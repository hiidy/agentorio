//go:build !unix

package proc

import "os"

// CanLock이 false면 중단된 작업과 진행 중인 작업을 구분할 수 없다.
const CanLock = false

func lockFile(*os.File) error { return nil }
func unlockFile(*os.File)     {}
