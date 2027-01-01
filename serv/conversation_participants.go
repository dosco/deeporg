package serv

import (
	"context"
	"database/sql"
	"slices"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Keep the bounded roster on the room. Its existing version fences sends,
// corrections and in-flight replies. Joining never installs a credential.
type conversationBot struct {
	ID      string `json:"id"`
	AddedBy string `json:"added_by"`
	Paused  bool   `json:"paused"`
}

type conversationBotChange struct {
	Version string `json:"version"`
	Bot     string `json:"bot_id"`
	Action  string `json:"action"`
}

func (v conversationView) activeBot(id string) bool {
	return slices.ContainsFunc(v.roster, func(b conversationBot) bool { return b.ID == id && !b.Paused })
}

// Visibility and participation are independent. Even the name of a bot
// assigned to a restricted label can disclose private information.
func (s *graphjinService) visibleConversationBots(ctx context.Context, v conversationView) []conversationBot {
	var visible []conversationBot
	for _, b := range v.roster {
		if b.ID != primaryBotID(v.account, b.AddedBy) && b.AddedBy != v.Me {
			if _, stamp := s.conversationProfile(ctx, b.ID, b.AddedBy); stamp == "" {
				continue
			}
		}
		visible = append(visible, b)
	}
	return visible
}

func (s *graphjinService) saveConversationRoster(ctx context.Context, v conversationView) error {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("conversations", "id").Where(workOwnerScope(ctx, v.OwnerID), gql.Eq("scope_key", v.scope), gql.Eq("id", v.ID), gql.Eq("revision", v.Revision+1)).Update(map[string]any{"bot_roster": jsonText(v.roster)}))
	if err != nil {
		return err
	}
	if len(rows) != 1 || !core.SourceAccessStillCurrent(ctx) {
		return errConversationChanged
	}
	return nil
}

func (s *graphjinService) changeConversationBot(ctx context.Context, id string, c conversationBotChange) error {
	if !validReviewText(c.Bot, 191) {
		return errConversationBot
	}
	return s.conversationTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		v, err := s.conversationFor(ctx, id)
		if err != nil {
			return err
		}
		if c.Version != v.Version {
			return errConversationChanged
		}
		i := slices.IndexFunc(v.roster, func(b conversationBot) bool { return b.ID == c.Bot })
		if c.Action == "join" {
			if i >= 0 || len(v.roster) >= conversationMaxPeople {
				return errConversationBot
			}
			if _, stamp := s.conversationProfile(ctx, c.Bot, v.Me); stamp == "" {
				return errConversationBot
			}
			v.roster = append(v.roster, conversationBot{ID: c.Bot, AddedBy: v.Me})
		} else {
			if i < 0 || (v.roster[i].AddedBy != v.Me && v.OwnerID != v.Me) {
				return errConversationBot
			}
			switch c.Action {
			case "pause":
				v.roster[i].Paused = true
			case "resume":
				if v.roster[i].AddedBy != v.Me {
					return errConversationBot
				}
				if _, stamp := s.conversationProfile(ctx, c.Bot, v.Me); stamp == "" {
					return errConversationBot
				}
				v.roster[i].Paused = false
			case "leave":
				v.roster = slices.Delete(v.roster, i, i+1)
			default:
				return errConversationInvalid
			}
		}
		if err := s.moveConversation(ctx, tx, v, v.Head, taskRandomHex()); err != nil {
			return err
		}
		return s.saveConversationRoster(ctx, v)
	})
}
