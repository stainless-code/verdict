package hostsandbox

import "time"

const (
	// ProbeTime is how long the first launch in a sandbox may take.
	ProbeTime = 15 * time.Second
	// mountTime is for each mount past the first promptMounts. bubblewrap before
	// 0.12 reads the whole mount table again after every mount: 2,500 of them
	// took it 7 seconds where 0.13 took a tenth of one, and a small or loaded
	// machine needs several times that.
	mountTime    = 30 * time.Millisecond
	promptMounts = 200
)

// ProbeTimeOf is [ProbeTime] and what the mounts of argv, a launch, may take
// beyond it.
func ProbeTimeOf(argv []string) time.Duration {
	mounts := 0
	// An option's operands are passed over: a link's text is any text, "--" too.
	for i := 1; i < len(argv) && argv[i] != "--"; i += 1 + bwrapOperands[argv[i]] {
		switch argv[i] {
		case ROBind, Bind, roBindTryOption, roBindFDOption, Tmpfs:
			mounts++
		}
	}
	return probeTime(mounts)
}

func probeTime(mounts int) time.Duration {
	extra := time.Duration(max(0, mounts-promptMounts)) * mountTime
	return ProbeTime + extra - extra%time.Second // whole seconds, for the refusal's text
}
