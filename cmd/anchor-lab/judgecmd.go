package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Anchor-Terminal/anchorlab/judge"
)

// judgeCmd asks the judge about a picture from a terminal on the box, the way the site does through
// the stats service: the same policy, the same questions, the same model. It needs no root and
// sends the picture nowhere but the judge's model server on this machine.
//
//	anchor-lab judge logo.png
//	anchor-lab judge -policy logo -scores photo.jpg
func judgeCmd(args []string) error {
	fs := flag.NewFlagSet("judge", flag.ExitOnError)
	policy := fs.String("policy", "logo", "which policy: "+strings.Join(policyNames(), ", "))
	base := fs.String("url", envOr("ANCHOR_LAB_JUDGE", "http://127.0.0.1:8081"), "the judge's model server, on this machine")
	scores := fs.Bool("scores", false, "print each question's score as well")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: anchor-lab judge [-policy logo] [-scores] <picture.png|.jpg>")
	}
	if !judge.Local(*base) {
		return errors.New("-url: the judge's model server is on this machine, never somewhere else")
	}
	raw, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	sv := judge.Server{Base: *base}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	v, err := judge.Judge(ctx, sv.Ask, judge.Request{V: judge.RequestVersion, ID: "terminal", Policy: *policy, Image: base64.StdEncoding.EncodeToString(raw)})
	if err != nil {
		return err
	}
	fmt.Println(v)
	if *scores {
		names := make([]string, 0, len(v.Scores))
		for n := range v.Scores {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Printf("  %-14s %.3f\n", n, v.Scores[n])
		}
	}
	return nil
}

func policyNames() []string {
	var out []string
	for n := range judge.Policies {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
