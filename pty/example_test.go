//go:build linux

package pty_test

import (
	"bufio"
	"fmt"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/pty"
)

func TestExampleOpen(t *testing.T) {
	test.RequireExampleOutput(t, ExampleOpenWithSize, "ready")
}

func ExampleOpenWithSize() {
	master, slave, err := pty.OpenWithSize(pty.Size{Rows: 24, Columns: 80})
	if err != nil {
		panic(err)
	}
	defer master.Close()
	defer slave.Close()

	_, err = fmt.Fprintln(slave, "ready")
	if err != nil {
		panic(err)
	}
	line, err := bufio.NewReader(master).ReadString('\n')
	if err != nil {
		panic(err)
	}
	fmt.Println(strings.TrimRight(line, "\r\n"))

	// With a usable devpts multiplexer, the terminal displays:
	//
	//	ready
}
