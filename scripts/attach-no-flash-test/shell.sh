#!/bin/bash
# The other session: a shell with some output, to switch from.
seq 1 200 | sed 's/^/shell line /'
echo SHELL-OK
exec bash
