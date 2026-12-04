// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

import (
	"context"
	"errors"
	"fmt"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// SendGuard is the last check before the socket. a stanza that would reach
// someone not on Allow is not sent: anything to us or an allowed jid goes
// out, and so does plumbing (acks, delivery and retry receipts, presence,
// syncs, prekeys). it is a denylist of outward kinds, so a new kind added
// upstream gets through until it is listed here.
type SendGuard struct {
	// Allow holds user, group or newsletter jids. a user matches by phone
	// number or lid, whichever the lid store can map to.
	Allow []types.JID
	// Panic turns a block into a panic, for tests and the mock.
	Panic bool
}

var ErrSendBlocked = errors.New("blocked by send guard")

// mex mutations, both variants. 8621797084555037 is also the desktop id of
// the subscribed newsletters query upstream, so that query is blocked too.
var guardedMexMutations = map[string]struct{}{
	mutationUpdateTextStatus:          {},
	mutationMuteNewsletter:            {},
	mutationUnmuteNewsletter:          {},
	mutationUpdateNewsletter:          {},
	mutationCreateNewsletter:          {},
	mutationUnfollowNewsletter:        {},
	mutationFollowNewsletter:          {},
	mutationMuteNewsletterDesktop:     {},
	mutationUnmuteNewsletterDesktop:   {},
	mutationUpdateNewsletterDesktop:   {},
	mutationCreateNewsletterDesktop:   {},
	mutationUnfollowNewsletterDesktop: {},
	mutationFollowNewsletterDesktop:   {},
}

func (cli *Client) guardSend(ctx context.Context, node *waBinary.Node) error {
	g := cli.SendGuard
	kind, targets := outwardTargets(node)
	if kind == "" {
		return nil
	}
	var blocked string
	if len(targets) == 0 {
		blocked = kind
	}
	for _, target := range targets {
		if !cli.sendAllowed(ctx, g, target) {
			blocked = fmt.Sprintf("%s to %s", kind, target)
			break
		}
	}
	if blocked == "" {
		return nil
	}
	err := fmt.Errorf("%w: %s", ErrSendBlocked, blocked)
	if g.Panic {
		panic(fmt.Sprintf("%v\n%s", err, node.String()))
	}
	cli.Log.Warnf("%v", err)
	return err
}

// outwardTargets says what kind of outward stanza node is and who it would
// reach. an empty kind is plumbing. no targets means it is never allowed.
func outwardTargets(node *waBinary.Node) (kind string, targets []types.JID) {
	switch node.Tag {
	case "message":
		to, _ := attrJID(node.Attrs["to"])
		targets = append(targets, to)
		// a dm also fans out per device, check those too. a group's
		// participants are its members, the group itself is the target.
		if to.Server == types.DefaultUserServer || to.Server == types.HiddenUserServer {
			participants, _ := node.GetOptionalChildByTag("participants")
			for _, child := range participants.GetChildrenByTag("to") {
				jid, _ := attrJID(child.Attrs["jid"])
				targets = append(targets, jid)
			}
		}
		return "message", targets
	case "receipt":
		switch typ, _ := node.Attrs["type"].(string); typ {
		case "read", "played", "view":
			to, _ := attrJID(node.Attrs["to"])
			return typ + " receipt", []types.JID{to}
		}
	case "chatstate", "call":
		to, _ := attrJID(node.Attrs["to"])
		return node.Tag, []types.JID{to}
	case "iq":
		return outwardIQ(node)
	}
	return "", nil
}

func outwardIQ(node *waBinary.Node) (kind string, targets []types.JID) {
	xmlns, _ := node.Attrs["xmlns"].(string)
	if xmlns == "w:mex" {
		query, _ := node.GetOptionalChildByTag("query")
		id, _ := query.Attrs["query_id"].(string)
		if _, ok := guardedMexMutations[id]; ok {
			return "mex mutation " + id, nil
		}
		return "", nil
	}
	if typ, _ := node.Attrs["type"].(string); typ != "set" {
		return "", nil
	}
	switch xmlns {
	case "w:sync:app:state":
		// the same iq fetches, only a patch makes it a write
		sync, _ := node.GetOptionalChildByTag("sync")
		for _, collection := range sync.GetChildrenByTag("collection") {
			if _, ok := collection.GetOptionalChildByTag("patch"); ok {
				return "app state patch", nil
			}
		}
	case "w:g2":
		to, _ := attrJID(node.Attrs["to"])
		return "group change", []types.JID{to}
	case "w:profile:picture":
		if target, ok := attrJID(node.Attrs["target"]); ok {
			return "picture change", []types.JID{target}
		}
		return "picture change", nil
	case "blocklist":
		item, _ := node.GetOptionalChildByTag("item")
		jid, _ := attrJID(item.Attrs["jid"])
		return "blocklist change", []types.JID{jid}
	case "privacy":
		tokens, ok := node.GetOptionalChildByTag("tokens")
		if !ok {
			return "privacy change", nil
		}
		for _, token := range tokens.GetChildrenByTag("token") {
			jid, _ := attrJID(token.Attrs["jid"])
			targets = append(targets, jid)
		}
		return "privacy token", targets
	case "disappearing_mode", "newsletter", "tos", "w:qr":
		return xmlns + " change", nil
	}
	return "", nil
}

func attrJID(val any) (types.JID, bool) {
	switch v := val.(type) {
	case types.JID:
		return v, !v.IsEmpty()
	case string:
		jid, err := types.ParseJID(v)
		return jid, err == nil && !jid.IsEmpty()
	}
	return types.EmptyJID, false
}

func (cli *Client) sendAllowed(ctx context.Context, g *SendGuard, jid types.JID) bool {
	if jid.IsEmpty() {
		return false
	}
	if cli.isOwnOrAllowed(g, jid) {
		return true
	}
	if cli.Store.LIDs == nil {
		return false
	}
	alt, err := cli.Store.GetAltJID(ctx, jid)
	if err != nil {
		cli.Log.Warnf("Send guard failed to map %s: %v", jid, err)
		return false
	}
	return !alt.IsEmpty() && cli.isOwnOrAllowed(g, alt)
}

func (cli *Client) isOwnOrAllowed(g *SendGuard, jid types.JID) bool {
	if sameUser(jid, cli.getOwnID()) || sameUser(jid, cli.getOwnLID()) {
		return true
	}
	for _, allowed := range g.Allow {
		if sameUser(jid, allowed) {
			return true
		}
	}
	return false
}

func sameUser(a, b types.JID) bool {
	return a.User == b.User && a.Server == b.Server && !b.IsEmpty()
}
