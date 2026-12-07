package core

import (
	"errors"
	"io"
	"os"
	"runtime"
)

func ReadPrivateFile(path string, limit int64) ([]byte, error) {
	info, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	return readPrivateFile(path, info, limit)
}

func privateFileAllowed(info os.FileInfo, limit int64) bool {
	return info.Mode().IsRegular() && info.Size() <= limit && (runtime.GOOS == "windows" || info.Mode().Perm()&0077 == 0)
}

func sameFileVersion(a, b os.FileInfo) bool {
	return a != nil && b != nil && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime()) && os.SameFile(a, b)
}

func readPrivateFile(path string, info os.FileInfo, limit int64) ([]byte, error) {
	if !privateFileAllowed(info, limit) {
		return nil, errors.New("private_file_permissions")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !sameFileVersion(info, opened) {
		return nil, errors.New("private_file_changed")
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("private_file_too_large")
	}
	return b, e
}

func PrivateDirectory(path string) error {
	if e := os.MkdirAll(path, 0700); e != nil {
		return e
	}
	info, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return errors.New("private_directory_permissions")
	}
	return nil
}
