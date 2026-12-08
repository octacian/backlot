//go:build darwin || linux

package native

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestOwnedChildGroupRejectsCallerAuthority(t *testing.T) {
	for _, pid := range []int{0, 1, os.Getpid(), syscall.Getpgrp()} {
		if err := SettleChildGroup(&os.Process{Pid: pid}, 20*time.Millisecond); err == nil {
			t.Fatalf("caller/invalid group %d accepted", pid)
		}
	}
	if _, err := UnreapedChildExited(nil); err == nil {
		t.Fatal("nil child accepted")
	}
}

func TestOwnedChildGroupRejectsSharedGroupWithoutSignalling(t *testing.T) {
	input, release, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = input.Close(); _ = release.Close() }()
	child := exec.Command("sh", "-c", "read token")
	child.Stdin = input
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	// This owned fork intentionally shares the caller group: observations cannot
	// authorize signalling that group. Release its private stdin, then reap it.
	err = SettleChildGroup(child.Process, 20*time.Millisecond)
	if err == nil {
		t.Error("shared caller group accepted")
	}
	if _, writeErr := fmt.Fprintln(release, "finish"); writeErr != nil {
		t.Fatal(writeErr)
	}
	if waitErr := child.Wait(); waitErr != nil {
		t.Fatal("unrelated/shared group was signalled", waitErr)
	}
}
