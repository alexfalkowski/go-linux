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
	test.RequireExampleOutput(t, ExampleOpen, "ready")
}

func ExampleOpen() {
	master, slave, err := pty.Open()
	if err != nil {
		panic(err)
	}
	defer master.Close()
	defer slave.Close()

	err = pty.SetSize(master, pty.Size{Rows: 24, Columns: 80})
	if err != nil {
		panic(err)
	}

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
