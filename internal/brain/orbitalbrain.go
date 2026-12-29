package brain

// Orbital Brain v1/v2 native adapter.
// v3: Naive Bayes (sparse) + semantic prototype cosine + fuzzy typo
// normalization, conversational basic Q&A, deep Windows catalog
// (Settings/Control Panel/admin/files/network/hardware/security/
// accessibility/troubleshooting), A-Z knowledge, fallback chains
// (easy method first: direct launch/protocol > Windows search > settings
// page > keyboard), exact-obedience: only stated clauses, negation stops,
// ambiguous asks, risky steps carry RequiresApproval and still pass the
// local approval gate. A brain can never approve its own risky actions.

import (
	"archive/zip"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed brainv2/model.json
var embeddedBrainV2 []byte

//go:embed brainv2/knowledge.json
var embeddedKnowledge []byte

type nbModel struct {
	Version        int                           `json:"version"`
	Labels         []string                      `json:"labels"`
	Vocab          []string                      `json:"vocab"`
	LogPrior       []float64                     `json:"logPrior"`
	LogProb        [][]float64                   `json:"logProb"` // v1 dense
	LogProbSparse  []map[string]float64          `json:"logProbSparse"`
	LogProbDefault []float64                     `json:"logProbDefault"`
	Threshold      float64                       `json:"threshold"`
	Margin         float64                       `json:"margin"`
	Prototypes     map[string]map[string]float64 `json:"prototypes"`
	IDF            map[string]float64            `json:"idf"`
	WordVocab      []string                      `json:"wordVocab"`
	Risky          []string                      `json:"risky"`
	vidx           map[string]int
	wordSet        map[string]bool
	riskySet       map[string]bool
	// v7.3 Brain v4: optional orbital-neural-v1 half of the package.
	// When present and valid, Predict ensembles 0.65 neural +
	// 0.35 NB; when absent/corrupt, NB alone (fallback/rollback).
	neural    *neuralModel
	neuralErr error // why the neural half was dropped, if it was
	kb        []kbEntry
}

var (
	defaultBrain   *nbModel
	defaultBrainMu sync.Mutex
)

// DefaultBrainPlan is the built-in Brain v3 planner (no package install
// needed). Selected packages still take precedence in main.
func loadDefaultBrain() *nbModel {
	defaultBrainMu.Lock()
	defer defaultBrainMu.Unlock()
	if defaultBrain == nil {
		m, err := parseBrainModel(embeddedBrainV2)
		if err != nil {
			return nil
		}
		defaultBrain = m
	}
	return defaultBrain
}

func DefaultBrainPlan(text string) ([]PlanStep, string) {
	m := loadDefaultBrain()
	if m == nil {
		return nil, ""
	}
	return m.PlanExact(text)
}

var (
	gateBrain     *nbModel
	gateBrainPath string
	gateBrainMu   sync.Mutex
)

// V5GateFrom is V5Gate against an installed Brain v5 package
// (gate 0.30/0.06), falling back to the embedded brain only when
// no package is installed. Cached by path.
func V5GateFrom(path, text string) (intent string, conf, margin, threshold, marginMin float64, risky, ok bool) {
	if path != "" {
		gateBrainMu.Lock()
		if gateBrainPath != path || gateBrain == nil {
			if m, err := LoadOrbitalBrain(path); err == nil {
				gateBrain, gateBrainPath = m, path
			}
		}
		m := gateBrain
		gateBrainMu.Unlock()
		if m != nil && gateBrainPath == path {
			intent, conf, margin = m.Predict(text)
			return intent, conf, margin, m.Threshold, m.Margin, m.risky(intent), true
		}
	}
	return V5Gate(text)
}

// V5Gate exposes the Brain v5 intent classifier as the
// wrong-trigger gate in front of Brain v6 execution: the LLM
// proposes, v5 + deterministic rules dispose. Threshold/margin
// are the shipped gate values (0.30 / 0.06 class).
func V5Gate(text string) (intent string, conf, margin, threshold, marginMin float64, risky, ok bool) {
	m := loadDefaultBrain()
	if m == nil {
		return "", 0, 0, 0.30, 0.06, false, false
	}
	intent, conf, margin = m.Predict(text)
	return intent, conf, margin, m.Threshold, m.Margin, m.risky(intent), true
}

// HasNeural reports whether the v4 neural half loaded and is in use.
func (m *nbModel) HasNeural() bool { return m != nil && m.neural != nil }

// NeuralParams is the verified trainable parameter count (0 = NB only).
func (m *nbModel) NeuralParams() int64 {
	if m == nil || m.neural == nil {
		return 0
	}
	return m.neural.params
}

func parseBrainModel(data []byte) (*nbModel, error) {
	if len(data) == 0 || len(data) > maxBrainModelBytes {
		return nil, fmt.Errorf("orbital brain model missing or too large")
	}
	var m nbModel
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	m.vidx = make(map[string]int, len(m.Vocab))
	for i, v := range m.Vocab {
		m.vidx[v] = i
	}
	m.wordSet = make(map[string]bool, len(m.WordVocab))
	for _, w := range m.WordVocab {
		m.wordSet[w] = true
	}
	m.riskySet = make(map[string]bool, len(m.Risky))
	for _, r := range m.Risky {
		m.riskySet[r] = true
	}
	if m.Threshold == 0 {
		m.Threshold = 0.30
	}
	if m.Margin == 0 {
		m.Margin = 0.04
	}
	return &m, nil
}

// maxBrainModelBytes caps model.json wherever it is loaded from
// (zip entry or folder). parseBrainModel enforces the same cap, but
// the read itself must be capped first (v7.0 audit S4): previously
// the buffer was pre-allocated from the zip header's declared
// UncompressedSize64 and then appended without limit, so a crafted
// .orbitalbrain could OOM the app before any validation ran.
const maxBrainModelBytes = 64 << 20

// readBrainModelCapped reads at most limit bytes. A declared size
// over the limit is rejected before allocating or reading anything;
// a stream that grows past the limit (lying header) is cut off by
// LimitReader and rejected.
func readBrainModelCapped(rc io.Reader, declared uint64, limit int64) ([]byte, error) {
	if declared > uint64(limit) {
		return nil, fmt.Errorf("orbital brain model too large: declared %d bytes (max %d)", declared, limit)
	}
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("orbital brain model too large: over %d bytes", limit)
	}
	return data, nil
}

// brainPackageFiles are the only entries read from a package, each
// with its own cap (declared size checked before allocation).
var brainPackageFiles = map[string]int64{
	"model.json":        maxBrainModelBytes, // NB v1-v3.1
	"model_nb.json":     maxBrainModelBytes, // NB half of Brain v4
	"model_neural.json": maxNeuralMetaBytes,
	"weights.bin":       maxNeuralWeightByte,
	"knowledge.json":    8 << 20,
}

// readBrainPackage reads the wanted entries from a folder or a
// .orbitalbrain zip. Missing optional entries are simply absent.
func readBrainPackage(path string) (map[string][]byte, error) {
	out := map[string][]byte{}
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		for name, limit := range brainPackageFiles {
			fp := filepath.Join(path, name)
			if lst, err := os.Lstat(fp); err == nil && lst.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("orbital brain: symlink not allowed: %s", name)
			}
			f, err := os.Open(fp)
			if err != nil {
				continue
			}
			var declared uint64
			if fst, err := f.Stat(); err == nil && fst.Size() > 0 {
				declared = uint64(fst.Size())
			}
			data, err := readBrainModelCapped(f, declared, limit)
			_ = f.Close()
			if err != nil {
				return nil, err
			}
			out[name] = data
		}
		return out, nil
	}
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if len(r.File) > 2000 {
		return nil, fmt.Errorf("orbital brain: too many entries in package")
	}
	for _, f := range r.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("orbital brain: symlink not allowed in package")
		}
		limit, want := brainPackageFiles[f.Name]
		if !want {
			continue
		}
		if _, dup := out[f.Name]; dup {
			return nil, fmt.Errorf("orbital brain: duplicate entry %s", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := readBrainModelCapped(rc, f.UncompressedSize64, limit)
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		out[f.Name] = data
	}
	return out, nil
}

// LoadOrbitalBrain loads an NB package (v1-v3.1: model.json) or a
// Brain v4 orbital-neural-v1 package (model_nb.json +
// model_neural.json + weights.bin + knowledge.json). The NB half
// is required; a missing/corrupt neural half degrades to NB alone
// (neuralErr records why) instead of failing the whole brain, so
// Brain Update can never leave the user brainless. A package with
// no usable NB half errors, and main falls back to the embedded
// Brain v3 / rollback brain.
func LoadOrbitalBrain(path string) (*nbModel, error) {
	files, err := readBrainPackage(path)
	if err != nil {
		return nil, err
	}
	nbData := files["model.json"]
	if len(nbData) == 0 {
		nbData = files["model_nb.json"]
	}
	if len(nbData) == 0 {
		return nil, fmt.Errorf("orbital brain: no model.json/model_nb.json in package")
	}
	m, err := parseBrainModel(nbData)
	if err != nil {
		return nil, err
	}
	if kbData := files["knowledge.json"]; len(kbData) > 0 {
		if kb, err := parseKnowledge(kbData); err == nil {
			m.kb = kb
		}
	}
	metaJSON, weights := files["model_neural.json"], files["weights.bin"]
	if len(metaJSON) == 0 && len(weights) == 0 {
		return m, nil // plain NB package (v3.1 and earlier)
	}
	neural, err := parseNeural(metaJSON, weights)
	if err != nil {
		m.neuralErr = err
		return m, nil
	}
	// Ensemble needs the same label set (order may differ; Predict
	// maps by name). Mismatch -> NB alone, never a wrong blend.
	if len(neural.meta.Labels) != len(m.Labels) {
		m.neuralErr = fmt.Errorf("orbital neural: %d labels vs NB %d",
			len(neural.meta.Labels), len(m.Labels))
		return m, nil
	}
	for _, l := range m.Labels {
		if _, ok := neural.labelIndex[l]; !ok {
			m.neuralErr = fmt.Errorf("orbital neural: label %q missing", l)
			return m, nil
		}
	}
	m.neural = neural
	if neural.meta.Threshold > 0 {
		m.Threshold = neural.meta.Threshold
	}
	if neural.meta.Margin > 0 {
		m.Margin = neural.meta.Margin
	}
	for _, r := range neural.meta.Risky {
		m.riskySet[r] = true
	}
	return m, nil
}

func parseKnowledge(data []byte) ([]kbEntry, error) {
	var doc struct {
		Entries []kbEntry `json:"entries"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Entries) == 0 || len(doc.Entries) > 5000 {
		return nil, fmt.Errorf("orbital brain: bad knowledge entry count %d", len(doc.Entries))
	}
	return doc.Entries, nil
}

func nbFeats(s string) []string {
	s = " " + strings.Join(strings.Fields(strings.ToLower(s)), " ") + " "
	ws := strings.Fields(s)
	var f []string
	for _, w := range ws {
		f = append(f, "w:"+w)
	}
	for i := 0; i+1 < len(ws); i++ {
		f = append(f, "b:"+ws[i]+" "+ws[i+1])
	}
	r := []rune(s)
	for i := 0; i+2 < len(r); i++ {
		f = append(f, "c:"+string(r[i:i+3]))
	}
	return f
}

func (m *nbModel) validate() error {
	if len(m.Labels) == 0 || len(m.Labels) > 512 {
		return fmt.Errorf("orbital brain: bad label count")
	}
	if len(m.Vocab) == 0 || len(m.Vocab) > 200000 {
		return fmt.Errorf("orbital brain: bad vocab size")
	}
	if len(m.LogPrior) != len(m.Labels) {
		return fmt.Errorf("orbital brain: dimension mismatch")
	}
	if len(m.LogProbSparse) > 0 {
		if len(m.LogProbSparse) != len(m.Labels) || len(m.LogProbDefault) != len(m.Labels) {
			return fmt.Errorf("orbital brain: sparse dimension mismatch")
		}
	} else {
		if len(m.LogProb) != len(m.Labels) {
			return fmt.Errorf("orbital brain: dimension mismatch")
		}
		for i := range m.Labels {
			if len(m.LogProb[i]) != len(m.Vocab) {
				return fmt.Errorf("orbital brain: logProb row %d width mismatch", i)
			}
		}
	}
	for _, v := range m.LogPrior {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("orbital brain: non-finite prior")
		}
	}
	return nil
}

// fuzzyNormalize corrects unknown ASCII tokens to the closest vocab word
// (edit distance 1, or 2 for long words) so typos still understand.
func (m *nbModel) fuzzyNormalize(s string) string {
	if len(m.wordSet) == 0 {
		return s
	}
	ws := strings.Fields(strings.ToLower(s))
	for i, w := range ws {
		if m.wordSet[w] || len(w) < 4 {
			continue
		}
		ascii := true
		for _, r := range w {
			if r > 127 {
				ascii = false
			}
		}
		if !ascii {
			continue
		}
		best, bestD := "", 3
		for cand := range m.wordSet {
			if abs(len(cand)-len(w)) > 2 {
				continue
			}
			d := editDist(w, cand, bestD)
			if d < bestD {
				best, bestD = cand, d
				if d == 1 {
					break
				}
			}
		}
		maxD := 1
		if len(w) >= 7 {
			maxD = 2
		}
		if best != "" && bestD <= maxD {
			ws[i] = best
		}
	}
	return strings.Join(ws, " ")
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func editDist(a, b string, cap int) int {
	la, lb := len(a), len(b)
	prev := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur := make([]int, lb+1)
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if cur[j] < rowMin {
				rowMin = cur[j]
			}
		}
		if rowMin > cap {
			return cap + 1
		}
		prev = cur
	}
	return prev[lb]
}
func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

// nbBlended is the NB+prototype blended score vector (existing
// Go Predict math, fuzzy typo normalization included).
func (m *nbModel) nbBlended(s string) []float64 {
	s = m.fuzzyNormalize(s)
	var idx []int
	for _, f := range nbFeats(s) {
		if i, ok := m.vidx[f]; ok {
			idx = append(idx, i)
		}
	}
	scores := make([]float64, len(m.Labels))
	for li := range m.Labels {
		sc := m.LogPrior[li]
		if len(m.LogProbSparse) > 0 {
			row, dflt := m.LogProbSparse[li], m.LogProbDefault[li]
			for _, i := range idx {
				if v, ok := row[strconv.Itoa(i)]; ok {
					sc += v
				} else {
					sc += dflt
				}
			}
		} else {
			for _, i := range idx {
				sc += m.LogProb[li][i]
			}
		}
		scores[li] = sc
	}
	mx := scores[0]
	for _, sc := range scores {
		if sc > mx {
			mx = sc
		}
	}
	probs := make([]float64, len(scores))
	z := 0.0
	for i, sc := range scores {
		probs[i] = math.Exp(math.Min(0, (sc-mx)/6.0))
		z += probs[i]
	}
	for i := range probs {
		probs[i] /= z
	}
	blended := probs
	if len(m.Prototypes) > 0 && len(m.IDF) > 0 {
		vec := map[string]float64{}
		for _, w := range strings.Fields(strings.ToLower(s)) {
			if idf, ok := m.IDF[w]; ok {
				vec[w] += idf
			}
		}
		norm := 0.0
		for _, v := range vec {
			norm += v * v
		}
		norm = math.Sqrt(norm)
		if norm == 0 {
			norm = 1
		}
		blended = make([]float64, len(probs))
		for li, label := range m.Labels {
			cos := 0.0
			proto := m.Prototypes[label]
			for w, v := range vec {
				cos += v / norm * proto[w]
			}
			if cos < 0 {
				cos = 0
			}
			blended[li] = 0.72*probs[li] + 0.28*cos
		}
	}
	return blended
}

// Predict: NB alone for v1-v3.1 packages; for Brain v4 the
// measured ensemble 0.65*neural_probs + 0.35*NB probs (NB blended
// scores normalized to sum 1, per SPEC.md), mapped by label name.
// Neural sees the raw text (its training/test-vector distribution);
// the NB half keeps fuzzy typo normalization. Guards in PlanExact
// run before/around this and are unchanged.
func (m *nbModel) Predict(s string) (string, float64, float64) {
	if len(m.Labels) == 0 || len(m.LogPrior) != len(m.Labels) {
		return "clarify", 0, 0
	}
	blended := m.nbBlended(s)
	if m.neural != nil {
		z := 0.0
		for _, v := range blended {
			z += v
		}
		if z <= 0 {
			z = 1
		}
		np := m.neural.PredictProba(s)
		ens := make([]float64, len(blended))
		for i, label := range m.Labels {
			ens[i] = neuralEnsembleW*np[m.neural.labelIndex[label]] +
				(1-neuralEnsembleW)*blended[i]/z
		}
		blended = ens
	}
	order := make([]int, len(blended))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return blended[order[a]] > blended[order[b]] })
	margin := blended[order[0]]
	if len(order) > 1 {
		margin -= blended[order[1]]
	}
	return m.Labels[order[0]], blended[order[0]], margin
}

var obApps = []string{"file explorer", "vs code", "microsoft store", "task manager", "control panel", "registry editor", "snipping tool", "media player", "sticky notes", "voice recorder", "davinci resolve", "android studio", "epic games", "adobe reader", "git bash", "prime video", "notepad", "calculator", "chrome", "edge", "capcut", "photoshop", "word", "excel", "powerpoint", "vlc", "spotify", "whatsapp", "telegram", "settings", "paint", "youtube", "gmail", "obs", "premiere", "discord", "zoom", "teams", "firefox", "opera", "brave", "winrar", "utorrent", "steam", "camera", "clock", "calendar", "store", "photos", "maps", "mail", "terminal", "powershell", "cmd", "skype", "anydesk", "teamviewer", "figma", "canva", "filmora", "audacity", "blender", "pycharm", "postman", "notion", "slack", "wordpad", "xbox", "solitaire", "messenger", "instagram", "facebook", "tiktok", "netflix", "hotstar", "explorer", "browser", "notes", "recycle bin"}
var obAppsBN = map[string]string{"নোটপ্যাড": "notepad", "ক্যালকুলেটর": "calculator", "ক্রোম": "chrome", "ক্যাপকাট": "capcut", "ওয়ার্ড": "word", "এক্সেল": "excel", "সেটিংস": "settings", "হোয়াটসঅ্যাপ": "whatsapp", "ইউটিউব": "youtube", "পেইন্ট": "paint", "ফটোশপ": "photoshop", "টেলিগ্রাম": "telegram", "ফেসবুক": "facebook", "মেসেঞ্জার": "messenger", "গ্যালারি": "photos", "ম্যাপ": "maps", "ক্যামেরা": "camera", "ক্যালেন্ডার": "calendar", "টাস্ক ম্যানেজার": "task manager", "কন্ট্রোল প্যানেল": "control panel"}
var obFolders = map[string]string{"downloads": "shell:Downloads", "documents": "shell:Personal", "desktop": "shell:Desktop", "pictures": "shell:My Pictures", "videos": "shell:My Video", "music": "shell:My Music", "home": "shell:Profile", "recent": "shell:Recent", "recycle bin": "shell:RecycleBinFolder", "this pc": "shell:MyComputerFolder", "ডাউনলোডস": "shell:Downloads", "ডকুমেন্টস": "shell:Personal", "ডেস্কটপ": "shell:Desktop", "ছবি": "shell:My Pictures", "ভিডিও": "shell:My Video"}
var obRiskyV1 = map[string]bool{"delete_file": true, "send_message": true, "shutdown": true, "restart": true, "lock": true, "wifi_toggle": true, "wifi_off": true}
var obClause = regexp.MustCompile(`(?i)\b(then|tarpor|tar pore|ebong|and then)\b|;|তারপর|এবং`)
var obNeg = regexp.MustCompile(`(?i)\b(korona|korbe na|don't|dont|do not|never)\b|\b(kholo|khulo|koro|chalao|dao|pathao|lagao) na\b|করো না|করবেন না|খুলো না|খুলবেন না|চালাও না|দিও না|করিস না`)

func obSlotApp(s string) string {
	// Word-boundary EN matching: "word" in "password" and "edge"
	// in "knowledge" must never slot an app (v7.0 R3). BN keeps
	// substring matching (suffixes attach).
	best := ""
	for _, a := range obApps {
		if containsPhraseTokens(s, a) &&
			(len(a) > len(best) || len(a) == len(best) && a < best) {
			best = a
		}
	}
	if best != "" {
		return best
	}
	bestBNLen := 0
	for k, v := range obAppsBN {
		if strings.Contains(s, k) && len([]rune(k)) > bestBNLen {
			best, bestBNLen = v, len([]rune(k))
		}
	}
	return best
}

func (m *nbModel) risky(intent string) bool {
	if len(m.riskySet) > 0 {
		return m.riskySet[intent]
	}
	return obRiskyV1[intent]
}

// knowledge lookup for how-to questions.
type kbEntry struct {
	ID       string   `json:"id"`
	Category string   `json:"category"`
	TitleEN  string   `json:"title_en"`
	TitleBN  string   `json:"title_bn"`
	Aliases  []string `json:"aliases"`
	HowtoEN  string   `json:"howto_en"`
	HowtoBN  string   `json:"howto_bn"`
	Command  string   `json:"command_or_shortcut"`
	Target   string   `json:"target,omitempty"`
	Risk     string   `json:"risk"`
}

var (
	kbEntries []kbEntry
	kbOnce    sync.Once
)

func loadKB() []kbEntry {
	kbOnce.Do(func() {
		var doc struct {
			Entries []kbEntry `json:"entries"`
		}
		_ = json.Unmarshal(embeddedKnowledge, &doc)
		kbEntries = doc.Entries
	})
	return kbEntries
}

// knowledge returns this package's knowledge base (Brain v4 ships
// 502 entries) or the embedded v3.1 one for older packages.
func (m *nbModel) knowledge() []kbEntry {
	if m != nil && len(m.kb) > 0 {
		return m.kb
	}
	return loadKB()
}

func kbLangBN(text string) bool {
	if strings.ContainsAny(text, "অআইঈউঊঋএঐওঔকখগঘঙচছজঝঞটঠডঢণতথদধনপফবভমযরলশষসহড়ঢ়য়") {
		return true
	}
	low := " " + strings.ToLower(text) + " "
	for _, h := range []string{" kivabe ", " kibhabe ", " koto ", " ki ", " konta ", " kothay ", " keno ", " bolo ", " dao ", " ache ", " korbo ", " bangladesh er ", " rajdhani "} {
		if strings.Contains(low, h) {
			return true
		}
	}
	return false
}

// knowledgeReply: how-to (deep Windows) + basic general-knowledge facts.
// Normal questions get normal answers in the user's language.
func knowledgeReply(text string) string { return knowledgeReplyKB(text, loadKB()) }

func knowledgeReplyKB(text string, kb []kbEntry) string {
	low := strings.ToLower(text)
	isHow := strings.Contains(low, "how ") || strings.Contains(low, "howto") ||
		strings.Contains(low, "kivabe") || strings.Contains(low, "kibhabe") ||
		strings.Contains(text, "কীভাবে") || strings.Contains(text, "কিভাবে") ||
		strings.Contains(low, "upay") || strings.Contains(text, "উপায়") ||
		strings.Contains(low, "kothay pabo") || strings.Contains(low, "where is") ||
		strings.Contains(low, "where do i") || strings.Contains(text, "কোথায় পাব")
	best, bestScore := -1, 0
	words := map[string]bool{}
	for _, w := range strings.Fields(low) {
		words[strings.Trim(w, "?.!,")] = true
	}
	for i, e := range kb {
		isFact := e.Category == "general knowledge"
		if !isHow && !isFact {
			continue
		}
		score := 0
		for _, a := range e.Aliases {
			al := strings.ToLower(a)
			if len(al) >= 4 && strings.Contains(low, al) {
				score += 4 + len(al)/12
			} else if isHow {
				for _, w := range strings.Fields(al) {
					if words[w] && len(w) > 2 {
						score++
					}
				}
			}
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 || bestScore < 4 {
		return ""
	}
	e := kb[best]
	if kbLangBN(text) {
		reply := e.HowtoBN
		if e.Category != "general knowledge" {
			reply = e.TitleBN + ": " + reply
		}
		if e.Command != "" && e.Category != "general knowledge" {
			reply += " (" + e.Command + ")"
		}
		return reply
	}
	reply := e.HowtoEN
	if e.Category != "general knowledge" {
		reply = e.TitleEN + ": " + reply
	}
	if e.Command != "" && e.Category != "general knowledge" {
		reply += " (" + e.Command + ")"
	}
	return reply
}

// deepMatch: deterministic deep-page slot match (Control Panel
// applets, .cpl/.msc, ms-settings URIs, shell folders, admin tools,
// concepts). Exact alias wins; otherwise distinctive-token overlap
// with alias/title words finds the exact page from a paraphrase
// ("adapter list ano" -> Network Connections, "dhakna bondho" ->
// Power Options). Needs an open/show verb or a bare short request,
// or a strong paraphrase score.
var deepStop = map[string]bool{
	"kholo": true, "khulo": true, "open": true, "dekhao": true, "show": true,
	"settings": true, "setting": true, "koro": true, "dao": true, "the": true,
	"a": true, "an": true, "ta": true, "er": true, "e": true, "ki": true,
	"korbo": true, "chai": true, "lagbe": true, "please": true, "ekto": true,
	"amar": true, "ami": true, "tumi": true, "hobe": true, "ache": true,
	"settings,": true, "windows": true, "page": true, "option": true,
	"control": true, "computer": true, "can": true, "you": true, "close": true, "bondho": true,
}

func deepTokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(strings.ToLower(s)) {
		w = strings.Trim(w, "?.!,()")
		if len(w) >= 3 && !deepStop[w] {
			out[w] = true
		}
	}
	return out
}

func deepMatch(clause string) (kbEntry, bool) { return deepMatchKB(clause, loadKB()) }

func deepMatchKB(clause string, kb []kbEntry) (kbEntry, bool) {
	// v6.4: a question or a close command NEVER deep-opens a page
	// ("can you control computer?", "close control panel").
	if IsQuestionForm(clause) || closeVerbPresent(clause) {
		return kbEntry{}, false
	}
	low := strings.ToLower(clause)
	hasVerb := false
	for _, v := range []string{"kholo", "khulo", "open", "dekhao", "dekhaw", "show", "launch", "start", "ber koro", "ber kore", "settings", "setting", "jao", "bring", "ano", "dao", "lagbe", "chai", "korbo", "dekhi", "dekhbo", "sajabo", "bodlabo", "atke", "thamabo", "milabo", "pete", "rakhar", "jog korbo", "ferot", "sabdhanota", "korar", "muche", "porishkar", "dhukbo", "check", "edit", "pick", "share", "pair", "list", "record"} {
		if strings.Contains(low, v) {
			hasVerb = true
			break
		}
	}
	if !hasVerb {
		for _, v := range []string{"খোলো", "খুলে", "দেখাও", "চালু", "সেটিংস", "বের করো", "যাও", "দাও", "করব", "চাই", "পাব", "সাজাব", "বদলাব", "দেখি", "রাখার", "যোগ", "ফেরত", "সাবধানতা", "মুছে", "ঢুকব", "তালিকা", "লগইন"} {
			if strings.Contains(clause, v) {
				hasVerb = true
				break
			}
		}
	}
	clauseToks := deepTokens(clause)
	best, bestScore, bestRaw := -1, 0.0, 0.0
	for i, e := range kb {
		// v6.5: default-apps page ONLY on explicit default change.
		if strings.Contains(e.Target, "defaultapps") && !ExplicitDefaultAppsIntent(clause) {
			continue
		}
		if e.Target == "" && e.Category != "concepts" {
			continue // guide-only only for concept entries
		}
		if e.Category == "general knowledge" {
			continue
		}
		score := 0.0
		for _, a := range e.Aliases {
			al := strings.ToLower(a)
			if len(al) >= 5 && strings.Contains(low, al) {
				score += 10 + float64(len(al))/10
			}
			if len([]rune(a)) >= 4 && strings.Contains(clause, a) {
				score += 10
			}
			for tok := range deepTokens(a) {
				if clauseToks[tok] {
					score += 2
				}
			}
		}
		for tok := range deepTokens(e.TitleEN) {
			if clauseToks[tok] {
				score += 2
			}
		}
		raw := score
		if e.Target != "" {
			score += 5 // launchable beats guide-only; tiebreak only,
			// never counts toward the match threshold below
		}
		if score > bestScore {
			best, bestScore, bestRaw = i, score, raw
		}
	}
	if best < 0 {
		return kbEntry{}, false
	}
	// Exact alias (score>=10) always; paraphrase needs verb + >=2
	// distinctive token hits, or a very strong score alone.
	if bestRaw >= 10 || (hasVerb && bestRaw >= 4) || bestRaw >= 8 {
		return kb[best], true
	}
	return kbEntry{}, false
}

// PlanExact returns steps + askReply. askReply != "" means do nothing, ask.
func (m *nbModel) PlanExact(text string) ([]PlanStep, string) {
	// Negation first (v7.0 R6), no bondho carve-out.
	if negatedActionCommand(text) {
		return nil, "ঠিক আছে, করছি না। / Okay, I will not do that."
	}
	// v6.4 guards: close closes; questions answer, never open.
	if st, ok := CloseCommandStep(text); ok {
		return []PlanStep{st}, ""
	}
	// v7.2: lawful search (adult/private included) before deepMatch.
	if steps, refusal, ok := SearchCommand(text); ok {
		if refusal != "" {
			return nil, refusal
		}
		return steps, ""
	}
	// v6.5: browser action intent beats deepMatch/NB/knowledge.
	if st, ok := BrowserCommandStep(text); ok {
		return []PlanStep{st}, ""
	}
	if IsQuestionForm(text) && !readOnlyQuestion(text) {
		if st, ok := PoliteRequestStep(text); ok {
			return []PlanStep{st}, ""
		}
		if kr := knowledgeReplyKB(text, m.knowledge()); kr != "" {
			return nil, kr
		}
		if ci := chatMatch(text); ci != "" && chatReplies[ci] != "" {
			return []PlanStep{{Action: "reply", Text: chatReplies[ci], Status: "pending"}}, ""
		}
		return nil, "হ্যাঁ, আমি এই ল্যাপটপ নিয়ন্ত্রণ করতে পারি — অ্যাপ খোলা/বন্ধ, সেটিংস, টাইপ, ক্লিক, স্ক্রিনশট। ঠিক কী করতে হবে বলুন। / Yes, I can control this laptop — open/close apps, settings, type, click, screenshots. Tell me exactly what to do."
	}
	if kr := knowledgeReplyKB(text, m.knowledge()); kr != "" {
		return nil, kr
	}
	if obNeg.MatchString(text) {
		return nil, "ঠিক আছে, করছি না। / Okay, I will not do that."
	}
	var steps []PlanStep
	for _, c := range obClause.Split(text, -1) {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		lowC := strings.ToLower(c)
		riskyVerb := false
		for _, rv := range []string{"shutdown", "restart", "delete", "format", "uninstall", "install koro", "send koro", "pathao"} {
			if strings.Contains(lowC, rv) {
				riskyVerb = true
			}
		}
		if strings.Contains(c, "শাটডাউন") || strings.Contains(c, "রিস্টার্ট") || strings.Contains(c, "মুছে") {
			riskyVerb = true
		}
		if e, ok := deepMatchKB(c, m.knowledge()); ok && e.Target == "" && !riskyVerb {
			// Concept/guide entry: explain, never auto-execute.
			txt := e.HowtoEN
			if kbLangBN(c) {
				txt = e.HowtoBN
			}
			steps = append(steps, PlanStep{Action: "reply", Text: txt,
				Label: e.TitleEN, LabelBN: e.TitleBN, Status: "pending"})
			continue
		} else if e, ok := deepMatchKB(c, m.knowledge()); ok && !riskyVerb {
			st := PlanStep{Action: "open", Target: e.Target, Label: "Open " + e.TitleEN,
				LabelBN: e.TitleBN + " খোলা", Status: "pending",
				RequiresApproval: e.Risk == "approval",
				Fallbacks:        [][]PlanStep{searchChain(e.TitleEN), {openStep("settings", "Open Settings")}}}
			steps = append(steps, st)
			continue
		}
		if ci := chatMatch(c); ci != "" {
			steps = append(steps, m.obStep(ci, "", c))
			continue
		}
		intent, conf, margin := m.Predict(c)
		if len(obNum.FindAllString(c, -1)) >= 2 && strings.ContainsAny(c, "+-*/×÷") {
			intent, conf, margin = "calculate", 1, 1
		}
		app := obSlotApp(c)
		// Slot+verb rules: "capcut kholo" is open_app even if CapCut-edit
		// intents score higher; "wifi settings" opens the Wi-Fi page.
		if strings.Contains(lowC, "wifi") && (strings.Contains(lowC, "setting") || strings.Contains(c, "সেটিংস")) {
			intent = "wifi_on"
		} else if app != "" && intent != "close_app" && intent != "uninstall_app" && intent != "install_app" && intent != "kill_app" &&
			(strings.Contains(lowC, "kholo") || strings.Contains(lowC, "khulo") || strings.Contains(lowC, "open") ||
				strings.Contains(lowC, "chalu") || strings.Contains(lowC, "launch") || strings.Contains(lowC, "start") ||
				strings.Contains(c, "খোলো") || strings.Contains(c, "চালু")) {
			if !strings.HasPrefix(intent, "settings_") && intent != "task_manager" && intent != "control_panel" && app != "settings" {
				intent = "open_app"
			}
		}
		if intent == "clarify" || conf < m.Threshold || margin < m.Margin {
			// Slot+verb evidence can rescue a low-confidence short command.
			if !(app != "" && intent == "open_app") && intent != "wifi_on" {
				return nil, "ঠিক বুঝিনি — কোন কাজটা করব, একটু পরিষ্কার বলুন। / Please clarify exactly what to do."
			}
		}
		if (intent == "open_app" || intent == "close_app" || intent == "uninstall_app" || intent == "install_app" || intent == "kill_app") && app == "" {
			return nil, "কোন অ্যাপ? নামটা বলুন। / Which app?"
		}
		steps = append(steps, m.obStep(intent, app, c))
	}
	if len(steps) == 0 {
		return nil, "ঠিক বুঝিনি — কোন কাজটা করব, একটু পরিষ্কার বলুন। / Please clarify exactly what to do."
	}
	return steps, ""
}

// searchChain: Windows Search fallback (Start > type > Enter).
func searchChain(query string) []PlanStep {
	return []PlanStep{
		{Action: "hotkey", Target: "ctrl+esc", Label: "Open Start search", LabelBN: "Start সার্চ খোলা", Status: "pending"},
		{Action: "type", Text: query, Label: "Type in search: " + query, LabelBN: "সার্চে লেখা: " + query, Status: "pending"},
		{Action: "hotkey", Target: "enter", Label: "Press Enter", LabelBN: "Enter চাপা", Status: "pending"},
	}
}
func settingsChain(page, query string) []PlanStep {
	return []PlanStep{
		{Action: "open", Target: "ms-settings:" + page, Label: "Open Settings page", LabelBN: "Settings পেজ খোলা", Status: "pending"},
	}
}
func openStep(target, label string) PlanStep {
	return PlanStep{Action: "open", Target: target, Label: label, LabelBN: label, Status: "pending"}
}
func hotkeyStep(combo, label string) PlanStep {
	return PlanStep{Action: "hotkey", Target: combo, Label: label, LabelBN: label, Status: "pending"}
}

var obSettingsPage = map[string]string{
	"settings_display": "display", "settings_sound": "sound", "settings_network": "network",
	"settings_apps": "appsfeatures", "settings_update": "windowsupdate", "settings_privacy": "privacy",
	"settings_accessibility": "easeofaccess", "settings_power": "powersleep",
	"wifi_on": "network-wifi", "wifi_off": "network-wifi", "bluetooth_toggle": "bluetooth",
	"airplane_mode": "network-airplanemode", "dark_mode": "personalization-colors",
	"light_mode": "personalization-colors", "night_light": "nightlight",
	"focus_assist": "quiethours", "storage_check": "storagesense", "disk_cleanup": "storagesense",
	"antivirus_scan": "windowsdefender", "firewall_settings": "windowsdefender",
	"user_accounts": "yourinfo", "date_time_settings": "dateandtime",
	"language_settings": "regionlanguage", "mouse_settings": "mousetouchpad",
	"keyboard_settings": "typing", "printer_settings": "printers",
	"camera_settings": "privacy-webcam", "microphone_settings": "privacy-microphone",
	"hotspot": "network-mobilehotspot", "vpn_settings": "network-vpn",
	"proxy_settings": "network-proxy", "backup_settings": "backup",
	"recovery_settings": "recovery", "about_pc": "about", "startup_apps": "startupapps",
	"uninstall_app": "appsfeatures", "check_updates": "windowsupdate",
	"second_monitor": "display", "extend_display": "display", "duplicate_display": "display",
	"rotate_screen": "display", "resolution_settings": "display", "refresh_rate": "display-advanced",
	"hdr_settings": "display-hdr", "game_mode": "gaming-gamemode",
	"battery_saver": "batterysaver", "power_plan": "powersleep", "sleep_settings": "powersleep",
	"change_password": "signinoptions", "pin_settings": "signinoptions",
	"fingerprint": "signinoptions", "face_unlock": "signinoptions",
	"brightness_up": "display", "brightness_down": "display", "toggle_mute_mic": "privacy-microphone",
	"cast_display": "project", "share_screen": "project", "dictation": "typing",
	"performance_mode": "powersleep",
}

// togglePageIntents only open the Settings page (no state flip yet);
// their step label must say so, never imply toggled.
var togglePageIntents = map[string]bool{
	"wifi_on": true, "wifi_off": true, "bluetooth_toggle": true,
	"airplane_mode": true, "dark_mode": true, "light_mode": true,
	"night_light": true, "hotspot": true, "brightness_up": true,
	"brightness_down": true, "focus_assist": true, "battery_saver": true,
	"game_mode": true, "hdr_settings": true,
}

var obHotkey = map[string]string{
	"copy": "ctrl+c", "paste": "ctrl+v", "cut": "ctrl+x", "save": "ctrl+s",
	"undo": "ctrl+z", "redo": "ctrl+y", "select_all": "ctrl+a", "find_text": "ctrl+f",
	"new_tab": "ctrl+t", "close_tab": "ctrl+w", "refresh": "ctrl+r",
	"maximize": "win+up", "minimize": "win+down", "switch_window": "alt+tab",
	"show_desktop": "win+d", "zoom_in": "ctrl+plus", "zoom_out": "ctrl+minus",
	"window_snap_left": "win+left", "window_snap_right": "win+right",
	"task_view": "win+tab", "virtual_desktop_new": "ctrl+win+d",
	"clipboard_history": "win+v", "emoji_panel": "win+period", "dictation": "win+h",
	"widgets": "win+w", "xbox_game_bar": "win+g", "fullscreen": "f11",
	"browser_history": "ctrl+h", "browser_bookmarks": "ctrl+shift+o",
	"browser_downloads": "ctrl+j", "browser_private": "ctrl+shift+n",
	"incognito_zoom_reset": "ctrl+0", "snipping_tool": "win+shift+s",
	"screen_record": "win+alt+r", "print_document": "ctrl+p",
	"task_manager": "ctrl+shift+esc", "file_explorer_search": "ctrl+e",
}
var obOpenTarget = map[string]string{
	"task_manager": "task manager", "control_panel": "control panel",
	"device_manager": "devmgmt.msc", "services": "services.msc",
	"notes_app": "notepad", "calendar_app": "calendar", "mail_app": "mail",
	"maps_app": "maps", "store_app": "microsoft store", "photos_app": "photos",
	"music_app": "media player", "video_app": "media player",
	"news_weather":  "https://www.google.com/search?q=weather+today",
	"snipping_tool": "ms-screenclip:",
}

func (m *nbModel) obStep(intent, app, clause string) PlanStep {
	st := PlanStep{Label: intent, LabelBN: intent, Status: "pending", RequiresApproval: m.risky(intent)}
	low := strings.ToLower(clause)
	switch {
	case intent == "open_app":
		st.Action, st.Target = "open", app
		st.Fallbacks = [][]PlanStep{searchChain(app)}
	case intent == "close_app" || intent == "kill_app":
		st.Action, st.Target = "close_app", app
	case intent == "open_folder":
		st.Action, st.Target = "open", "explorer"
		for name, uri := range obFolders {
			if strings.Contains(low, name) || strings.Contains(clause, name) {
				st.Target = uri
			}
		}
		st.Fallbacks = [][]PlanStep{{openStep("explorer", "Open File Explorer")}}
	case intent == "search_web":
		st.Action, st.Target = "open", "https://www.google.com/search?q="+url.QueryEscape(obSlotQuery(clause))
	case intent == "type_text":
		st.Action, st.Text = "type", obSlotText(clause)
	case intent == "screenshot":
		st.Action = "screenshot"
		st.Fallbacks = [][]PlanStep{{hotkeyStep("win+shift+s", "Snipping Tool")}}
	case intent == "volume_up":
		st.Action, st.Target = "media", "vol_up"
		st.Fallbacks = [][]PlanStep{settingsChain("sound", "sound")}
	case intent == "volume_down":
		st.Action, st.Target = "media", "vol_down"
		st.Fallbacks = [][]PlanStep{settingsChain("sound", "sound")}
	case intent == "mute" || intent == "toggle_mute_mic":
		st.Action, st.Target = "media", "mute"
	case intent == "play_pause":
		st.Action, st.Target = "media", "play_pause"
	case intent == "next_track":
		st.Action, st.Target = "media", "next"
	case intent == "prev_track":
		st.Action, st.Target = "media", "prev"
	case intent == "battery" || intent == "system_stats" || intent == "storage_check":
		st.Action = "stats"
		if page, ok := obSettingsPage[intent]; ok {
			st.Fallbacks = [][]PlanStep{settingsChain(page, intent)}
		}
	case intent == "lock":
		st.Action = "lock"
		st.Fallbacks = [][]PlanStep{{hotkeyStep("win+l", "Lock (Win+L)")}}
	case intent == "scroll_down":
		st.Action, st.Target = "scroll", "down"
		st.Fallbacks = [][]PlanStep{{hotkeyStep("pagedown", "Page Down")}}
	case intent == "scroll_up":
		st.Action, st.Target = "scroll", "up"
		st.Fallbacks = [][]PlanStep{{hotkeyStep("pageup", "Page Up")}}
	case intent == "stop":
		st.Action, st.Text = "reply", "থামছি। / Stopping."
	case intent == "greeting":
		st.Action, st.Text = "reply", "হাই! আমি Orbital, কেমন আছো? বলো আজ কী করব। / Hi! I'm Orbital, how are you? Tell me what to do today."
	case intent == "help":
		st.Action, st.Text = "reply", "আমি অ্যাপ খুলতে, সেটিংস বদলাতে, ফাইল/ব্রাউজার/মিডিয়া/CapCut চালাতে, ভয়েসে কাজ করতে পারি। যেমন: \"নোটপ্যাড খোলো\", \"সাউন্ড বাড়াও\", \"wifi settings খোলো\"।"
	case intent == "time_date":
		now := time.Now()
		st.Action, st.Text = "reply", "এখন "+now.Format("3:04 PM")+", "+now.Format("Monday, 2 January 2006")+"।"
	case intent == "calculate":
		st.Action, st.Text = "reply", obCalculate(clause)
	case intent == "resume":
		st.Action, st.Text = "reply", "চালিয়ে যাচ্ছি। / Resuming."
	case chatReplies[intent] != "":
		st.Action, st.Text = "reply", chatReplies[intent]
	case approvalShellCmd[intent] != "":
		// Power/session classes: fixed command, Tier-3 shell card
		// always asks Allow (Safe ON or OFF) before anything runs.
		st.Action, st.Target = "shell", approvalShellCmd[intent]
		st.RequiresApproval = true
		st.Label, st.LabelBN = approvalLabel[intent], approvalLabel[intent]
	case intent == "empty_recycle_bin":
		st.Action, st.Target = "shell", "Clear-RecycleBin -Force -ErrorAction SilentlyContinue"
		st.RequiresApproval = true
		st.Label, st.LabelBN = "Empty Recycle Bin", "রিসাইকেল বিন খালি করা"
	case intent == "delete_file" || intent == "rename_file" || intent == "create_folder" ||
		intent == "zip_file" || intent == "unzip_file":
		if cmd, label, ok := fileShellCmd(intent, clause); ok {
			st.Action, st.Target = "shell", cmd
			st.RequiresApproval = true
			st.Label, st.LabelBN = label, label
		} else {
			st.Action, st.Text = "reply", fileAskText(intent)
		}
	case intent == "install_app":
		q := app
		if q == "" {
			q = obSlotQuery(clause)
		}
		if q == "" || q == clause {
			st.Action, st.Text = "reply", "কোন অ্যাপ ইনস্টল করব? নাম বলুন। / Which app should I install? Name it."
		} else {
			// Store search page; installing itself stays a user click
			// in Store (Tier-3 open card first: protocol target).
			st.Action, st.Target = "open", "ms-windows-store://search/?query="+url.QueryEscape(q)
			st.RequiresApproval = true
			st.Label, st.LabelBN = "Install "+q+" (Microsoft Store)", q+" ইনস্টল (Microsoft Store)"
		}
	case intent == "send_message":
		// Honest ask: recipient+text must be confirmed; never a
		// fake send. With both named, the final Enter is its own
		// Tier-3-flagged step via provider/Muse click tiering.
		st.Action, st.Text = "reply", obDescribe(intent, app, clause)
	case obHotkey[intent] != "":
		st.Action, st.Target = "hotkey", obHotkey[intent]
		if intent == "task_manager" {
			st.Fallbacks = [][]PlanStep{{openStep("task manager", "Open Task Manager")}, searchChain("task manager")}
		}
		if page, ok := obSettingsPage[intent]; ok {
			st.Fallbacks = append(st.Fallbacks, settingsChain(page, intent))
		}
	case obSettingsPage[intent] != "":
		if togglePageIntents[intent] {
			// Honest status (coverage P1-1): this opens the page
			// where the toggle lives; it does not flip the toggle.
			st.Label = "Open " + strings.ReplaceAll(intent, "_", " ") + " settings page (toggle is on this page)"
			st.LabelBN = st.Label
		}
		// Easy method first: direct settings protocol page, then Settings
		// search, then Windows search.
		st.Action, st.Target = "open", "ms-settings:"+obSettingsPage[intent]
		st.Fallbacks = [][]PlanStep{
			{openStep("settings", "Open Settings")},
			searchChain(strings.ReplaceAll(intent, "_", " ")),
		}
	case obOpenTarget[intent] != "":
		st.Action, st.Target = "open", obOpenTarget[intent]
		st.Fallbacks = [][]PlanStep{searchChain(strings.ReplaceAll(intent, "_", " "))}
	case intent == "deep_settings":
		st.Action, st.Text = "reply", "কোন সেটিংস পেজটা খুলব? নামটা বলো — যেমন network adapter, device manager, firewall। / Which settings page? Name it — e.g. network adapter, device manager, firewall."
	case intent == "concept_question":
		st.Action, st.Text = "reply", obConcept(clause)
	default:
		// CapCut edits, delete/send/shutdown/restart/install/uninstall,
		// zip, rename, create folder, sign out etc: approval-gated where
		// risky; describe honestly, never fake execution.
		st.Action, st.Text = "reply", obDescribe(intent, app, clause)
	}
	if st.Label == intent {
		st.Label = intent + " " + st.Target
		st.LabelBN = st.Label
	}
	return st
}

// obConcept: deep computer concepts explained simply (guide only;
// registry/service changes themselves stay approval-gated).
func obConcept(clause string) string {
	low := strings.ToLower(clause)
	bn := kbLangBN(clause)
	pick := func(b, e string) string {
		if bn {
			return b
		}
		return e
	}
	switch {
	case strings.Contains(low, "registry") || strings.Contains(clause, "রেজিস্ট্রি"):
		return pick("রেজিস্ট্রি হলো Windows-এর সেটিংসের ডাটাবেস। ভুল বদলালে সিস্টেম নষ্ট হতে পারে, তাই বদলাতে অনুমোদন লাগবে — গাইড চাইলে বলো।",
			"The registry is Windows' settings database. Wrong edits can break the system, so changes need approval — ask if you want a guide.")
	case strings.Contains(low, "service") || strings.Contains(clause, "সার্ভিস"):
		return pick("সার্ভিস হলো ব্যাকগ্রাউন্ডে চলা Windows প্রোগ্রাম (যেমন Windows Update)। বন্ধ/চালু করতে অনুমোদন লাগবে।",
			"Services are background Windows programs (like Windows Update). Starting/stopping them needs approval.")
	case strings.Contains(low, "bios") || strings.Contains(low, "uefi"):
		return pick("BIOS/UEFI হলো কম্পিউটার চালুর প্রথম সফটওয়্যার, হার্ডওয়্যার ঠিক করে Windows লোড করে।",
			"BIOS/UEFI is the first software at power-on; it checks hardware and loads Windows.")
	case strings.Contains(low, "driver"):
		return pick("ড্রাইভার হলো হার্ডওয়্যার (প্রিন্টার, গ্রাফিক্স, ওয়াইফাই) চালানোর সফটওয়্যার। আপডেট/রোলব্যাক Device Manager থেকে হয়।",
			"A driver is software that runs hardware (printer, graphics, Wi-Fi). Update/rollback happens in Device Manager.")
	case strings.Contains(low, "firewall"):
		return pick("ফায়ারওয়াল নেটওয়ার্ক ট্রাফিক পাহারা দেয় — কোন অ্যাপ ইন্টারনেটে যাবে/আসবে তা নিয়ন্ত্রণ করে।",
			"The firewall guards network traffic — it controls which apps can send/receive over the network.")
	case strings.Contains(low, "dns"):
		return pick("DNS ওয়েবসাইটের নামকে IP ঠিকানায় বদলে দেয়, যেমন ফোনবুক।",
			"DNS turns website names into IP addresses, like a phonebook.")
	case strings.Contains(low, "ip"):
		return pick("IP ঠিকানা হলো নেটওয়ার্কে তোমার ডিভাইসের নম্বর, যেমন বাড়ির ঠিকানা।",
			"An IP address is your device's number on the network, like a house address.")
	case strings.Contains(low, "ram"):
		return pick("RAM হলো চলমান কাজের অস্থায়ী মেমোরি; ROM/স্টোরেজে ফাইল স্থায়ী থাকে।",
			"RAM is temporary memory for running work; storage/ROM keeps files permanently.")
	case strings.Contains(low, "cpu"):
		return pick("CPU হলো কম্পিউটারের মস্তিষ্ক — সব হিসাব আর নির্দেশ চালায়।",
			"The CPU is the computer's brain — it runs all calculations and instructions.")
	case strings.Contains(low, "partition"):
		return pick("পার্টিশন হলো ডিস্কের ভাগ (C:, D:)। বদলাতে অনুমোদন লাগবে, ডাটা ঝুঁকি আছে।",
			"A partition is a section of a disk (C:, D:). Changing it needs approval; data is at risk.")
	case strings.Contains(low, "safe mode"):
		return pick("Safe Mode-এ Windows শুধু জরুরি ড্রাইভার নিয়ে চালু হয়, সমস্যা খুঁজতে কাজে লাগে।",
			"Safe Mode starts Windows with only essential drivers, useful for troubleshooting.")
	case strings.Contains(low, "virtual memory") || strings.Contains(low, "cache"):
		return pick("এটা RAM-এর সাহায্যকারী অস্থায়ী জায়গা, যাতে বেশি কাজ একসাথে চলতে পারে।",
			"It is temporary helper space for RAM so more work can run at once.")
	default:
		return pick("কোন বিষয়টা বুঝিয়ে বলব? নির্দিষ্ট করে জিজ্ঞেস করো — যেমন 'registry ki' বা 'driver ki'।",
			"Which topic should I explain? Ask specifically — e.g. 'what is a driver?'")
	}
}

// approvalShellCmd: fixed Tier-3 commands for power/session intents.
// The shell tier always shows an Allow card; deny = nothing runs.
var approvalShellCmd = map[string]string{
	"shutdown": "shutdown /s /t 0", "restart": "shutdown /r /t 0",
	"sleep":     "rundll32 powrprof.dll,SetSuspendState 0,1,0",
	"hibernate": "shutdown /h", "sign_out": "shutdown /l",
	"switch_user":      "tsdiscon",
	"restart_explorer": "Stop-Process -Name explorer -Force; Start-Process explorer",
}
var approvalLabel = map[string]string{
	"shutdown": "Shut down laptop", "restart": "Restart laptop",
	"sleep": "Sleep laptop", "hibernate": "Hibernate laptop",
	"sign_out": "Sign out", "switch_user": "Switch user",
	"restart_explorer": "Restart Explorer",
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// fileShellCmd builds a quoted-literal Tier-3 shell step when the
// clause names a concrete file/folder; otherwise ok=false and the
// caller asks honestly instead of guessing a target.
func fileShellCmd(intent, clause string) (string, string, bool) {
	paths := obPathRe.FindAllString(clause, -1)
	quoted := obQuotedRe.FindStringSubmatch(clause)
	name := ""
	if len(quoted) > 1 {
		name = strings.TrimSpace(quoted[1])
	}
	switch intent {
	case "create_folder":
		if name == "" {
			if m := obFolderNameRe.FindStringSubmatch(clause); len(m) > 1 {
				name = strings.TrimSpace(m[1])
			}
		}
		if name == "" {
			return "", "", false
		}
		return "New-Item -ItemType Directory -Force -Path (Join-Path $env:USERPROFILE " +
			psQuote("Desktop\\"+name) + ") | Out-Null", "Create folder " + name + " on Desktop", true
	case "delete_file":
		if len(paths) == 0 && name != "" {
			paths = []string{name}
		}
		if len(paths) == 0 {
			return "", "", false
		}
		return "Remove-Item -LiteralPath " + psQuote(paths[0]) + " -Recurse -Force",
			"Delete " + paths[0], true
	case "rename_file":
		if len(paths) >= 2 {
			return "Rename-Item -LiteralPath " + psQuote(paths[0]) + " -NewName " + psQuote(paths[1]),
				"Rename " + paths[0] + " to " + paths[1], true
		}
		return "", "", false
	case "zip_file":
		if len(paths) == 0 {
			return "", "", false
		}
		return "Compress-Archive -LiteralPath " + psQuote(paths[0]) + " -DestinationPath " +
			psQuote(paths[0]+".zip") + " -Force", "Zip " + paths[0], true
	case "unzip_file":
		if len(paths) == 0 {
			return "", "", false
		}
		return "Expand-Archive -LiteralPath " + psQuote(paths[0]) + " -Force",
			"Unzip " + paths[0], true
	}
	return "", "", false
}

func fileAskText(intent string) string {
	switch intent {
	case "delete_file":
		return "কোন ফাইলটা ডিলিট করব? পুরো নাম/পথ বলুন — তারপর অনুমোদন কার্ড আসবে। / Which file exactly? Give its name/path, then an approval card will appear."
	case "create_folder":
		return "ফোল্ডারের নাম কী হবে? / What should the folder be named?"
	case "rename_file":
		return "কোন ফাইল, নতুন নাম কী? দুটোই বলুন। / Which file, and its new name?"
	default:
		return "কোন ফাইলটা? নাম/পথ বলুন — তারপর অনুমোদন কার্ড আসবে। / Which file? Give its name/path, then an approval card will appear."
	}
}

var obPathRe = regexp.MustCompile(`[A-Za-z]:\\[^\s"']+|[^\s"']+\.(?:txt|pdf|docx?|xlsx?|pptx?|zip|rar|png|jpe?g|mp4|mp3|exe|msi)`)
var obQuotedRe = regexp.MustCompile(`["']([^"']{1,80})["']`)
var obFolderNameRe = regexp.MustCompile(`(?i)(?:folder|ফোল্ডার)\s+(?:named\s+|name\s+)?([A-Za-z0-9 _-]{1,40})`)

func obDescribe(intent, app, clause string) string {
	switch intent {
	case "shutdown":
		return "Shutdown-এর জন্য অনুমোদন লাগবে — Start > Power > Shut down। / Approval needed to shut down."
	case "restart":
		return "Restart-এর জন্য অনুমোদন লাগবে — Start > Power > Restart। / Approval needed to restart."
	case "sleep", "hibernate":
		return "Start > Power থেকে Sleep/Hibernate বেছে নিন, অনুমোদন ছাড়া আমি করব না।"
	case "delete_file", "empty_recycle_bin":
		return "ডিলিট ঝুঁকিপূর্ণ — কোন ফাইল নিশ্চিত করে অনুমোদন দিন। / Confirm exactly what to delete."
	case "send_message":
		return "মেসেজ পাঠানোর আগে লেখা ও প্রাপক নিশ্চিত করুন। / Confirm recipient and text before sending."
	case "install_app", "uninstall_app":
		return "Install/uninstall-এর জন্য অনুমোদন লাগবে — Settings > Apps থেকে করা যাবে।"
	case "capcut_trim", "capcut_text", "capcut_music", "capcut_export", "capcut_transition", "capcut_filter":
		return "CapCut খুলে এই এডিটটা করা যাবে — \"CapCut খোলো\" বলুন, তারপর ধাপে ধাপে গাইড করব।"
	case "sign_out", "switch_user":
		return "Sign out/switch user-এর জন্য অনুমোদন লাগবে।"
	default:
		return "বুঝেছি: " + clause + " — এই কাজটা Settings/সার্চ দিয়ে করা যাবে, গাইড চাইলে \"কীভাবে\" বলে জিজ্ঞেস করুন।"
	}
}

var obNum = regexp.MustCompile(`-?\d+(?:\.\d+)?`)

func obCalculate(clause string) string {
	nums := obNum.FindAllString(clause, -1)
	if len(nums) < 2 {
		return "হিসাবের সংখ্যা দুটো বলুন, যেমন 25 যোগ 17।"
	}
	a, _ := strconv.ParseFloat(nums[0], 64)
	b, _ := strconv.ParseFloat(nums[1], 64)
	low := strings.ToLower(clause)
	var r float64
	var op string
	switch {
	case strings.Contains(low, "jog") || strings.Contains(clause, "যোগ") || strings.Contains(clause, "+") || strings.Contains(low, "plus") || strings.Contains(low, "add"):
		r, op = a+b, "+"
	case strings.Contains(low, "biyog") || strings.Contains(clause, "বিয়োগ") || strings.Contains(clause, "-") || strings.Contains(low, "minus"):
		r, op = a-b, "-"
	case strings.Contains(low, "gun") || strings.Contains(clause, "গুণ") || strings.Contains(clause, "*") || strings.Contains(clause, "×") || strings.Contains(low, "multiply"):
		r, op = a*b, "×"
	case strings.Contains(low, "vag") || strings.Contains(clause, "ভাগ") || strings.Contains(clause, "/") || strings.Contains(clause, "÷") || strings.Contains(low, "divide"):
		if b == 0 {
			return "শূন্য দিয়ে ভাগ করা যায় না।"
		}
		r, op = a/b, "÷"
	default:
		r, op = a+b, "+"
	}
	return fmt.Sprintf("%g %s %g = %g", a, op, b, r)
}

func obSlotText(clause string) string {
	t := strings.TrimSpace(clause)
	low := strings.ToLower(t)
	for _, pf := range []string{"type ", "write ", "লিখো ", "টাইপ করো ", "likho ", "likhe dao "} {
		if strings.HasPrefix(low, pf) {
			t = strings.TrimSpace(t[len(pf):])
			break
		}
	}
	return strings.Trim(t, "\"'")
}
func obSlotQuery(clause string) string {
	t := strings.TrimSpace(clause)
	low := strings.ToLower(t)
	for _, pf := range []string{"search for ", "search ", "google ", "সার্চ করো ", "খোঁজো "} {
		if strings.HasPrefix(low, pf) {
			t = strings.TrimSpace(t[len(pf):])
			break
		}
	}
	for _, sf := range []string{" search koro", " khujo", " সার্চ করো"} {
		t = strings.TrimSuffix(strings.ToLower(t), sf)
	}
	return strings.TrimSpace(t)
}

// obStep kept for v1 tests/callers.
func obStep(intent, app, clause string) PlanStep {
	m := &nbModel{riskySet: obRiskyV1}
	return m.obStep(intent, app, clause)
}
