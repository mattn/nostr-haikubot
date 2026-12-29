// Command mecabdict builds the dictionary of nostr-haikubot, for MeCab.
//
// It converts the ipa-neologd dictionary of kagome and userdic.txt, so that
// the words and their costs are the same as with kagome, and compiles them
// with mecab-dict-index into a directory. It needs the mecab-utils and mecab-ipadic packages of
// Debian.
package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ikawaha/kagome-dict-ipa-neologd"
	"github.com/ikawaha/kagome-dict/dict"
	"golang.org/x/text/encoding/japanese"
)

const (
	// 名詞,固有名詞,一般 in left-id.def and right-id.def
	userContext = 1288

	// kagome has no costs for the words of a user dictionary. With this one
	// the verdicts were the same as with kagome over go-haiku's testdata and
	// 5155 posts from the relays. A lower one breaks かせいだ at せい, and a
	// higher one loses words.
	userCost = 4000
)

// userCosts has the words of the user dictionary that need another cost.
// These have to win against 一 and 人 (ニン), but not against 一 and 人前.
var userCosts = map[string]int{"一人": 1700, "二人": 1700}

// columns of the IPA dictionary. go-haiku does not use the inflectional type
// and the reading.
const (
	inflectionalType = 4
	baseForm         = 6
	reading          = 7
	numColumns       = 9
)

func main() {
	index := flag.String("index", "/usr/lib/mecab/mecab-dict-index", "path to mecab-dict-index")
	ipadic := flag.String("ipadic", "/usr/share/mecab/dic/ipadic", "source directory of the IPA dictionary, in EUC-JP")
	userdic := flag.String("userdic", "userdic.txt", "user dictionary of kagome")
	out := flag.String("out", "dic", "output directory")
	flag.Parse()

	if err := build(*index, *ipadic, *userdic, *out); err != nil {
		log.Fatal(err)
	}
}

func build(index, ipadic, userdic, dic string) error {
	tmp, err := os.MkdirTemp("", "mecabdict-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.MkdirAll(dic, 0o755); err != nil {
		return err
	}

	// The definitions of the IPA dictionary are those of NEologd, too.
	for _, name := range []string{
		"char.def", "unk.def", "feature.def", "left-id.def", "right-id.def",
		"pos-id.def", "rewrite.def", "matrix.def", "dicrc",
	} {
		b, err := os.ReadFile(filepath.Join(ipadic, name))
		if err != nil {
			return err
		}
		if b, err = japanese.EUCJP.NewDecoder().Bytes(b); err != nil {
			return fmt.Errorf("%v: %w", name, err)
		}
		if name == "dicrc" {
			// the charset of the definitions
			b = bytes.ReplaceAll(b, []byte("EUC-JP"), []byte("UTF-8"))
		}
		if err := os.WriteFile(filepath.Join(tmp, name), b, 0o644); err != nil {
			return err
		}
		if name == "dicrc" {
			if err := os.WriteFile(filepath.Join(dic, name), b, 0o644); err != nil {
				return err
			}
		}
	}

	if err := writeFile(filepath.Join(tmp, "neologd.csv"), writeSystem); err != nil {
		return err
	}
	if err := run(index, "-d", tmp, "-o", dic, "-f", "utf8", "-t", "utf8"); err != nil {
		return err
	}
	if err := shareFeatures(filepath.Join(dic, "sys.dic")); err != nil {
		return err
	}

	csv := filepath.Join(tmp, "user.csv")
	if err := writeFile(csv, func(w *bufio.Writer) error { return writeUser(w, userdic) }); err != nil {
		return err
	}
	return run(index, "-d", tmp, "-u", filepath.Join(dic, "user.dic"), "-f", "utf8", "-t", "utf8", csv)
}

func run(name string, args ...string) error {
	if b, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %w: %s", name, err, b[max(0, len(b)-1000):])
	}
	return nil
}

func writeFile(name string, write func(w *bufio.Writer) error) error {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	if err := write(w); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}

func quote(s string) string {
	if strings.ContainsAny(s, `,"`) {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

func writeRow(w io.Writer, surface string, left, right, cost int, features []string) {
	fmt.Fprintf(w, "%s,%d,%d,%d", quote(surface), left, right, cost)
	for _, f := range features {
		fmt.Fprintf(w, ",%s", quote(f))
	}
	fmt.Fprintln(w)
}

// writeSystem writes all words of ipa-neologd.
func writeSystem(w *bufio.Writer) error {
	d := ipaneologd.Dict()
	da := d.Index.Da
	rows := 0

	emit := func(surface string, id int) error {
		for i := id; i <= id+int(d.Index.Dup[int32(id)]); i++ {
			features := make([]string, 0, numColumns)
			for _, pos := range d.POSTable.POSs[i] {
				features = append(features, d.POSTable.NameList[pos])
			}
			features = append(features, d.Contents[i]...)
			if len(features) != numColumns {
				return fmt.Errorf("unexpected number of columns of %q: %v", surface, len(features))
			}
			rows++
			// NEologd has 無水 as む水, too, as cheap as any noun. It splits
			// 飛び込む水 into 飛び込 and む水.
			if rest, ok := strings.CutPrefix(surface, "む"); ok && features[baseForm] == "無"+rest {
				continue
			}
			features[inflectionalType], features[reading] = "*", "*"
			m := d.Morphs[i]
			writeRow(w, surface, int(m.LeftID), int(m.RightID), int(m.Weight), features)
		}
		return nil
	}

	// The words are only in the double array: walk through it. A word ends
	// with a NUL, whose node has the negated id.
	var walk func(p int, key []byte) error
	walk = func(p int, key []byte) error {
		for ch := range 256 {
			q := int(da[p].Base) + ch
			if q < 0 || q >= len(da) || q == p || int(da[q].Check) != p {
				continue
			}
			var err error
			if ch != 0 {
				err = walk(q, append(key, byte(ch)))
			} else if da[q].Base <= 0 {
				err = emit(string(key), int(-da[q].Base))
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(0, nil); err != nil {
		return err
	}
	if rows != len(d.Morphs) {
		return fmt.Errorf("found %v words of %v", rows, len(d.Morphs))
	}
	log.Println("system dictionary:", rows, "words")
	return nil
}

// writeUser writes the words of a user dictionary of kagome, with the same
// three features: part of speech, words, reading.
func writeUser(w *bufio.Writer, name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	records, err := dict.NewUserDicRecords(f)
	if err != nil {
		return err
	}
	for _, r := range records {
		cost, ok := userCosts[r.Text]
		if !ok {
			cost = userCost
		}
		writeRow(w, r.Text, userContext, userContext, cost, []string{
			r.Pos, strings.Join(r.Tokens, "/"), strings.Join(r.Yomi, "/"),
		})
	}
	log.Println("user dictionary:", len(records), "words")
	return nil
}

// shareFeatures rewrites a compiled dictionary so that words with the same
// features share them. mecab-dict-index writes them once for each word.
func shareFeatures(name string) error {
	const (
		magicID    = 0xef718f77
		headerSize = 72
		tokenSize  = 16
	)
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	le := binary.LittleEndian
	if len(b) < headerSize || le.Uint32(b)^magicID != uint32(len(b)) {
		return errors.New("not a dictionary of MeCab: " + name)
	}
	tokens := headerSize + int(le.Uint32(b[24:]))
	features := tokens + int(le.Uint32(b[28:]))
	if features+int(le.Uint32(b[32:])) != len(b) {
		return errors.New("unexpected size: " + name)
	}

	offsets := map[string]uint32{}
	var shared []byte
	for t := tokens; t < features; t += tokenSize {
		s := b[features+int(le.Uint32(b[t+8:])):]
		s = s[:bytes.IndexByte(s, 0)+1]
		p, ok := offsets[string(s)]
		if !ok {
			p = uint32(len(shared))
			offsets[string(s)] = p
			shared = append(shared, s...)
		}
		le.PutUint32(b[t+8:], p)
	}
	before := len(b)
	b = append(b[:features], shared...)
	le.PutUint32(b[32:], uint32(len(shared)))
	le.PutUint32(b, uint32(len(b))^magicID)
	log.Printf("%v: %vMB to %vMB", name, before>>20, len(b)>>20)
	return os.WriteFile(name, b, 0o644)
}
