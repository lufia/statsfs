package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	var err error
	switch {
	case len(os.Args) == 4 && os.Args[1] == "trace":
		err = checkTrace(os.Args[2])
		if err == nil {
			err = checkClone(os.Args[3])
		}
	case len(os.Args) == 3 && os.Args[1] == "logs":
		err = checkLogs(os.Args[2])
	case len(os.Args) == 3 && os.Args[1] == "metrics":
		err = checkMetrics(os.Args[2])
	default:
		fmt.Fprintln(os.Stderr, "usage: check.go trace STDOUT CLONE | logs STDOUT | metrics STDOUT")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func checkClone(path string) (err error) {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open clone: %w", err)
	}
	defer func() {
		err = errors.Join(err, file.Close())
	}()
	var id strings.Builder
	buf := make([]byte, 1)
	for {
		n, readErr := file.Read(buf)
		if n > 0 {
			id.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("read clone: %w", readErr)
		}
	}
	value := id.String()
	number := strings.TrimSuffix(value, "\n")
	if !strings.HasSuffix(value, "\n") || number == "" || number[0] == '0' ||
		strings.Trim(number, "0123456789") != "" {
		return fmt.Errorf("unexpected clone ID: %q", value)
	}
	if n, err := file.Read(buf); n != 0 || err != io.EOF {
		return fmt.Errorf("clone did not return EOF: n=%d err=%v", n, err)
	}
	return nil
}
