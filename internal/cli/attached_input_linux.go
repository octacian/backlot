package cli

import "golang.org/x/sys/unix"

const attachedGetTermios = unix.TCGETS
const attachedSetTermios = unix.TCSETS
