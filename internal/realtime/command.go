package realtime

// WorkerCommand is a cmd:worker message (workerCommandSchema, S:site-profile.ts:72). The union has
// one member: cmd "site_profile_switch".
type WorkerCommand struct {
	Cmd     string `json:"cmd"`
	Profile string `json:"profile"`
	Actor   string `json:"actor"`
}

// siteProfiles is SITE_PROFILES (S:site-profile.ts).
var siteProfiles = []string{"bka", "wbn"}

// ParseWorkerCommand parses a cmd:worker message like workerCommandSchema.safeParse.
func ParseWorkerCommand(raw []byte) (WorkerCommand, error) {
	o, err := decodeMsgObject(raw)
	if err != nil {
		return WorkerCommand{}, err
	}
	c := WorkerCommand{Cmd: o.enum("cmd", []string{"site_profile_switch"})}
	if o.err != nil {
		return WorkerCommand{}, o.err
	}
	c.Profile = o.enum("profile", siteProfiles)
	c.Actor = o.str("actor")
	if o.err != nil {
		return WorkerCommand{}, o.err
	}
	return c, nil
}
