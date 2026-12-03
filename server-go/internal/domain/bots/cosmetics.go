package bots

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
)

// SupportedHalos lists the verified cosmetic halo IDs matching server/app/economy/tank_halos.py::SUPPORTED.
var SupportedHalos = []int{5500002, 5500004, 5500005, 5500006, 5500007}

// DefaultAvatarID is the fallback avatar ID when a saved virtual bot has a retired icon.
const DefaultAvatarID = 2801001

// CosmeticCatalog holds the verified virtual bot cosmetic pools from bot_cosmetic_catalog.json.
type CosmeticCatalog struct {
	SchemaVersion   int              `json:"schemaVersion"`
	Skins           map[string][]int `json:"skins"`
	Avatars         []int            `json:"avatars"`
	Backgrounds     []int            `json:"backgrounds"`
	AvatarRollCount int              `json:"avatarRollCount"`

	avatarSet map[int]struct{}
	haloPool  []int
}

// BotCosmeticState holds per-bot cosmetic fields rolled by Roll / PrepareSelection.
type BotCosmeticState struct {
	TankID          int
	TankExt         int
	CosmeticsTankID int
	Avatar          int
	DecorateID      int
	HaloID          int
	InRoom          bool
}

// CosmeticSelectionState mirrors the room/lobby selection state passed to PrepareSelection.
type CosmeticSelectionState struct {
	Resuming             bool
	InBattle             bool
	TankTest             bool
	BotCosmeticsPrepared bool
	Bots                 []*BotCosmeticState
}

// CosmeticRNG abstracts CPython random.Random / random.SystemRandom for bot_cosmetics.py.
type CosmeticRNG interface {
	ChoiceIndex(n int) int
	RandRange(n int) int
	Clone() CosmeticRNG
}

// CosmeticSeededRNG reproduces CPython 3's random.Random(seed) _randbelow_with_getrandbits
// and getstate()/setstate() cloning used by bot_cosmetics.py::_look_rng.
type CosmeticSeededRNG struct {
	mt    [624]uint32
	index int
}

// NewCosmeticSeededRNG constructs a CPython-identical random.Random(seed) for cosmetic rolls.
func NewCosmeticSeededRNG(seed int64) *CosmeticSeededRNG {
	r := &CosmeticSeededRNG{}
	r.seed(seed)
	return r
}

func (r *CosmeticSeededRNG) seed(seed int64) {
	var u uint64
	if seed < 0 {
		u = uint64(-seed)
	} else {
		u = uint64(seed)
	}
	var key []uint32
	for u > 0 {
		key = append(key, uint32(u&0xffffffff))
		u >>= 32
	}
	if len(key) == 0 {
		key = []uint32{0}
	}
	r.initByArray(key)
}

func (r *CosmeticSeededRNG) initGenrand(s uint32) {
	r.mt[0] = s
	for i := 1; i < 624; i++ {
		r.mt[i] = 1812433253*(r.mt[i-1]^(r.mt[i-1]>>30)) + uint32(i)
	}
	r.index = 624
}

func (r *CosmeticSeededRNG) initByArray(key []uint32) {
	r.initGenrand(19650218)
	i, j := 1, 0
	k := 624
	if len(key) > k {
		k = len(key)
	}
	for ; k > 0; k-- {
		r.mt[i] = (r.mt[i] ^ ((r.mt[i-1] ^ (r.mt[i-1] >> 30)) * 1664525)) + key[j] + uint32(j)
		i++
		j++
		if i >= 624 {
			r.mt[0] = r.mt[623]
			i = 1
		}
		if j >= len(key) {
			j = 0
		}
	}
	for k = 623; k > 0; k-- {
		r.mt[i] = (r.mt[i] ^ ((r.mt[i-1] ^ (r.mt[i-1] >> 30)) * 1566083941)) - uint32(i)
		i++
		if i >= 624 {
			r.mt[0] = r.mt[623]
			i = 1
		}
	}
	r.mt[0] = 0x80000000
}

func (r *CosmeticSeededRNG) genrandInt32() uint32 {
	if r.index >= 624 {
		var kk int
		mag01 := [2]uint32{0, 0x9908b0df}
		for kk = 0; kk < 624-397; kk++ {
			y := (r.mt[kk] & 0x80000000) | (r.mt[kk+1] & 0x7fffffff)
			r.mt[kk] = r.mt[kk+397] ^ (y >> 1) ^ mag01[y&1]
		}
		for ; kk < 623; kk++ {
			y := (r.mt[kk] & 0x80000000) | (r.mt[kk+1] & 0x7fffffff)
			r.mt[kk] = r.mt[kk+(397-624)] ^ (y >> 1) ^ mag01[y&1]
		}
		y := (r.mt[623] & 0x80000000) | (r.mt[0] & 0x7fffffff)
		r.mt[623] = r.mt[396] ^ (y >> 1) ^ mag01[y&1]
		r.index = 0
	}
	y := r.mt[r.index]
	r.index++
	y ^= y >> 11
	y ^= (y << 7) & 0x9d2c5680
	y ^= (y << 15) & 0xefc60000
	y ^= y >> 18
	return y
}

func (r *CosmeticSeededRNG) getrandbits32(k int) uint32 {
	if k <= 0 {
		return 0
	}
	if k >= 32 {
		return r.genrandInt32()
	}
	return r.genrandInt32() >> uint(32-k)
}

func (r *CosmeticSeededRNG) randbelow(n int) int {
	if n <= 1 {
		return 0
	}
	k := bits.Len(uint(n))
	for {
		v := int(r.getrandbits32(k))
		if v < n {
			return v
		}
	}
}

// ChoiceIndex returns an index in [0, n) matching CPython's random.Random.choice.
func (r *CosmeticSeededRNG) ChoiceIndex(n int) int {
	return r.randbelow(n)
}

// RandRange advances the RNG matching CPython's random.Random.randrange(n).
func (r *CosmeticSeededRNG) RandRange(n int) int {
	return r.randbelow(n)
}

// Clone returns an independent copy of the RNG state (bot_cosmetics.py::_look_rng).
func (r *CosmeticSeededRNG) Clone() CosmeticRNG {
	cp := *r
	return &cp
}

type cryptoCosmeticRNG struct{}

func (cryptoCosmeticRNG) ChoiceIndex(n int) int {
	if n <= 1 {
		return 0
	}
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return int(binary.LittleEndian.Uint64(buf[:]) % uint64(n))
}

func (c cryptoCosmeticRNG) RandRange(n int) int {
	return c.ChoiceIndex(n)
}

func (c cryptoCosmeticRNG) Clone() CosmeticRNG {
	return c
}

var (
	defaultCosmeticOnce sync.Once
	defaultCosmeticCat  *CosmeticCatalog
	defaultCosmeticErr  error
)

// Catalog loads and caches bot_cosmetic_catalog.json (bot_cosmetics.py::catalog).
func DefaultCosmeticCatalog() (*CosmeticCatalog, error) {
	defaultCosmeticOnce.Do(func() {
		path, err := findCosmeticCatalogPath()
		if err != nil {
			defaultCosmeticErr = err
			return
		}
		defaultCosmeticCat, defaultCosmeticErr = LoadCosmeticCatalog(path)
	})
	return defaultCosmeticCat, defaultCosmeticErr
}

func findCosmeticCatalogPath() (string, error) {
	if dir := os.Getenv("BANGBANG_DATA_CONFIGS_DIR"); dir != "" {
		p := filepath.Join(dir, "bot_cosmetic_catalog.json")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	cur := cwd
	for {
		cand := filepath.Join(cur, "server", "data_configs", "bot_cosmetic_catalog.json")
		if _, statErr := os.Stat(cand); statErr == nil {
			return cand, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", errors.New("cosmetics: bot_cosmetic_catalog.json not found")
}

// LoadCosmeticCatalog reads and validates a CosmeticCatalog from a JSON file path.
func LoadCosmeticCatalog(path string) (*CosmeticCatalog, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return CosmeticCatalogFromJSON(data)
}

// CosmeticCatalogFromJSON parses and validates a CosmeticCatalog from JSON bytes.
func CosmeticCatalogFromJSON(data []byte) (*CosmeticCatalog, error) {
	var cat CosmeticCatalog
	if err := json.Unmarshal(data, &cat); err != nil {
		return nil, err
	}
	if cat.SchemaVersion != 1 {
		return nil, errors.New("cosmetics: unsupported bot cosmetic catalog")
	}
	cat.avatarSet = make(map[int]struct{}, len(cat.Avatars))
	for _, a := range cat.Avatars {
		cat.avatarSet[a] = struct{}{}
	}
	halos := append([]int(nil), SupportedHalos...)
	sort.Ints(halos)
	cat.haloPool = append([]int{0}, halos...)
	return &cat, nil
}

// ValidAvatar repairs legacy retired bot avatar IDs without consuming RNG
// (bot_cosmetics.py::valid_avatar).
func ValidAvatar(cat *CosmeticCatalog, value int) int {
	if cat == nil {
		return DefaultAvatarID
	}
	if _, ok := cat.avatarSet[value]; ok {
		return value
	}
	return DefaultAvatarID
}

// Roll assigns deterministic or random cosmetics to a virtual bot
// (bot_cosmetics.py::roll).
func Roll(cat *CosmeticCatalog, bot *BotCosmeticState, rng CosmeticRNG, skinOnly bool) error {
	if cat == nil {
		return errors.New("cosmetics: nil catalog")
	}
	if bot == nil {
		return errors.New("cosmetics: nil bot")
	}
	if rng == nil {
		rng = cryptoCosmeticRNG{}
	}
	choices := cat.Skins[strconv.Itoa(bot.TankID)]
	if len(choices) == 0 {
		return fmt.Errorf("cosmetics: bot tank %d has no verified cosmetic pool", bot.TankID)
	}
	bot.TankExt = choices[rng.ChoiceIndex(len(choices))]
	bot.CosmeticsTankID = bot.TankID
	if !skinOnly {
		avatarRNG := rng.Clone()
		// Preserve the old stream position so a narrower fashion pool cannot
		// change subsequent tank/skin/background draws in the seeded roster.
		rng.RandRange(cat.AvatarRollCount)
		bot.Avatar = cat.Avatars[avatarRNG.ChoiceIndex(len(cat.Avatars))]
		bot.DecorateID = cat.Backgrounds[rng.ChoiceIndex(len(cat.Backgrounds))]
		// Cosmetic-only stream: adding a halo must not advance the existing
		// seeded roster/tank/skin choices, nor the arena's gameplay RNG.
		haloRNG := rng.Clone()
		bot.HaloID = cat.haloPool[haloRNG.ChoiceIndex(len(cat.haloPool))]
	}
	return nil
}

// PrepareSelection rolls cosmetics for in-room bots unless resuming, in battle, tank test,
// or already prepared for the same tanks (bot_cosmetics.py::prepare_selection).
func PrepareSelection(cat *CosmeticCatalog, state *CosmeticSelectionState, rng CosmeticRNG) error {
	if state == nil || state.Resuming || state.InBattle || state.TankTest {
		return nil
	}
	var bots []*BotCosmeticState
	for _, b := range state.Bots {
		if b != nil && b.InRoom {
			bots = append(bots, b)
		}
	}
	wasPrepared := state.BotCosmeticsPrepared
	state.BotCosmeticsPrepared = false
	if wasPrepared {
		allMatch := true
		for _, b := range bots {
			if b.CosmeticsTankID != b.TankID {
				allMatch = false
				break
			}
		}
		if allMatch {
			return nil
		}
	}
	for _, b := range bots {
		if err := Roll(cat, b, rng, false); err != nil {
			return err
		}
	}
	return nil
}
