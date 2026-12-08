package cli

import "golang.org/x/sys/unix"

const attachedGetTermios = unix.TIOCGETA
const attachedSetTermios = unix.TIOCSETA
