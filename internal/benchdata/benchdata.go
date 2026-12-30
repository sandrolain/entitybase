// Package benchdata provides stable records and definitions for benchmarks.
package benchdata

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"strings"
)

const Entity = `{
	"name": "bench_items",
	"schema": {
		"type": "object",
		"required": ["owner", "group", "title", "body"],
		"properties": {
			"owner": {"type": "string"},
			"group": {"type": "integer"},
			"title": {"type": "string"},
			"body": {"type": "string"},
			"rank": {"type": "integer"},
			"tags": {"type": "array", "items": {"type": "string"}, "maxItems": 5}
		}
	},
	"indexes": ["owner", "group"],
	"search": ["title", "body"],
	"rules": {"read": "owner = $auth.sub", "create": "owner = $auth.sub", "update": "owner = $auth.sub", "delete": "owner = $auth.sub"}
}`

const SearchWord = "quartzfen"
const SearchSubstring = "needlephase"
const SearchOwner = "user-0"

var vocabulary = []string{
	"amber", "anchor", "apricot", "arcade", "arrow", "atlas", "autumn", "bamboo", "beacon", "birch",
	"bison", "blossom", "bluejay", "bonfire", "brook", "cabin", "cactus", "canary", "canyon", "cedar",
	"chisel", "cinder", "citron", "clover", "coast", "cobalt", "comet", "copper", "coral", "cosmos",
	"cricket", "crystal", "current", "dahlia", "delta", "desert", "dew", "diamond", "distant", "dolphin",
	"dragonfly", "drift", "dune", "eagle", "echo", "elm", "ember", "emerald", "estuary", "evening",
	"falcon", "fern", "festival", "field", "firefly", "fjord", "flint", "flower", "forest", "fossil",
	"foxglove", "frost", "galaxy", "garden", "garnet", "ginkgo", "glacier", "glade", "golden", "granite",
	"harbor", "hazel", "heather", "heron", "horizon", "icicle", "indigo", "island", "ivory", "jade",
	"jasmine", "jasper", "juniper", "kestrel", "lagoon", "lantern", "lavender", "leaf", "lemon", "lichen",
	"lilac", "linden", "lotus", "maple", "marble", "marigold", "marina", "meadow", "meteor", "midnight",
	"mineral", "mist", "monsoon", "moonstone", "moss", "mountain", "mulberry", "nebula", "nectar", "nightfall",
	"northwind", "nova", "oak", "oasis", "ocean", "olive", "onyx", "orchid", "otter", "owl",
	"palm", "panther", "papaya", "parchment", "pebble", "peony", "pepper", "petal", "phoenix", "pine",
	"planet", "plum", "pocket", "prairie", "prism", "quartz", "quiver", "rain", "raven", "reef",
	"ribbon", "river", "robin", "rose", "ruby", "saffron", "sage", "sail", "seaglass", "sequoia",
	"shadow", "shell", "silver", "skyline", "slate", "snowdrop", "solstice", "sparrow", "spruce", "starling",
	"stone", "storm", "summit", "sunbeam", "sunrise", "sunset", "swallow", "thistle", "thunder", "tide",
	"timber", "topaz", "trail", "tulip", "umber", "valley", "velvet", "violet", "volcano", "wander",
	"waterfall", "willow", "wind", "winter", "wren", "yarrow", "yellow", "zephyr", "zinnia", "zodiac",
	"acorn", "alpine", "aluminum", "anemone", "aster", "bayou", "bluebell", "bramble", "breeze", "buttercup",
}

type Record struct {
	ID   string
	Data []byte
}

func Records() int {
	value := os.Getenv("ENTITYBASE_BENCH_RECORDS")
	if value == "" {
		return 10000
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		panic(fmt.Sprintf("invalid ENTITYBASE_BENCH_RECORDS %q", value))
	}
	return n
}

func Generate(n int) []Record {
	if n < 0 {
		panic("negative record count")
	}
	rng := rand.New(rand.NewSource(0x5eed))
	records := make([]Record, n)
	for i := range records {
		var id [16]byte
		_, _ = rng.Read(id[:])
		millis := uint64(1704067200000 + i)
		id[0] = byte(millis >> 40)
		id[1] = byte(millis >> 32)
		id[2] = byte(millis >> 24)
		id[3] = byte(millis >> 16)
		id[4] = byte(millis >> 8)
		id[5] = byte(millis)
		id[6] = id[6]&0x0f | 0x70
		id[8] = id[8]&0x3f | 0x80
		var raw [32]byte
		hex.Encode(raw[:], id[:])
		canonicalID := fmt.Sprintf("%s-%s-%s-%s-%s", raw[0:8], raw[8:12], raw[12:16], raw[16:20], raw[20:32])
		title := make([]string, 5)
		body := make([]string, 22)
		for j := range title {
			title[j] = vocabulary[rng.Intn(len(vocabulary))]
		}
		for j := range body {
			body[j] = vocabulary[rng.Intn(len(vocabulary))]
		}
		if i%100 == 0 {
			title[0] = SearchWord
			body[0] = SearchSubstring
		}
		tags := make([]string, rng.Intn(6))
		for j := range tags {
			tags[j] = vocabulary[rng.Intn(len(vocabulary))]
		}
		data := struct {
			Owner string   `json:"owner"`
			Group int      `json:"group"`
			Title string   `json:"title"`
			Body  string   `json:"body"`
			Rank  int      `json:"rank"`
			Tags  []string `json:"tags"`
		}{Owner: fmt.Sprintf("user-%d", i%10), Group: i % 100, Title: joinWords(title), Body: joinWords(body), Rank: i, Tags: tags}
		encoded, err := json.Marshal(data)
		if err != nil {
			panic(err)
		}
		records[i] = Record{ID: canonicalID, Data: encoded}
	}
	return records
}

func joinWords(words []string) string {
	return strings.Join(words, " ")
}
