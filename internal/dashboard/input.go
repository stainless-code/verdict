package dashboard

type consoleEvent struct {
	kind    uint16
	char    uint16
	keyDown bool
}

const consoleKeyEvent = 0x0001

func keyInput(events []consoleEvent) bool {
	for _, e := range events {
		if e.kind == consoleKeyEvent && e.keyDown && e.char != 0 {
			return true
		}
	}
	return false
}
