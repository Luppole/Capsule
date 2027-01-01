package container

import (
	"fmt"
	"math/rand/v2"
)

var (
	adjectives = []string{
		"amber", "bold", "brave", "bright", "calm", "clever", "cosmic", "crisp", "daring", "eager",
		"gentle", "golden", "happy", "keen", "lively", "lucky", "mellow", "nimble", "polar", "proud",
		"quick", "quiet", "silver", "solar", "steady", "swift", "vivid", "warm", "wild", "witty",
	}
	nouns = []string{
		"apollo", "aurora", "beacon", "cassini", "comet", "cosmos", "eclipse", "falcon", "galaxy", "gemini",
		"hubble", "juno", "kepler", "lander", "meteor", "nebula", "nova", "orbit", "orion", "photon",
		"pioneer", "pulsar", "quasar", "rocket", "rover", "saturn", "shuttle", "titan", "vega", "voyager",
	}
)

// randomName picks a name such as "swift-voyager" that is not taken.
func randomName(taken func(string) bool) string {
	for i := 1; ; i++ {
		name := adjectives[rand.IntN(len(adjectives))] + "-" + nouns[rand.IntN(len(nouns))]
		if i > 10 {
			name = fmt.Sprintf("%s-%d", name, rand.IntN(100*i))
		}
		if !taken(name) {
			return name
		}
	}
}
