package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/config"
	"github.com/mleczakm/domofon/internal/store"
)

// DevPassword is the password of every account made by dev-seed (local development only).
const DevPassword = "domofon-dev-haslo"

// devSeed fills an empty local database with a community, residents and issues.
func devSeed(ctx context.Context, cfg config.Config, st *store.Store) error {
	if cfg.Production {
		return errors.New("dev-seed is for local development only")
	}
	t, err := st.CreateTenant(ctx, store.Tenant{Slug: "slowackiego2", Name: "Słowackiego 2", Address: "ul. Słowackiego 2, Radzymin",
		ManagerEmails: "zarzadca@example.com", AllowedSenderDomains: "example.com"})
	if err != nil {
		return fmt.Errorf("already seeded? %w", err)
	}
	if err := st.SetUnits(ctx, t.ID, []string{"1", "2", "3", "4", "12", "15", "27", "31"}); err != nil {
		return err
	}
	hash, err := auth.HashPassword(DevPassword)
	if err != nil {
		return err
	}
	mk := func(email, first, last, unit, role, status string, admin bool) (store.User, error) {
		u, err := st.CreateUser(ctx, store.User{Email: email, FirstName: first, LastName: last, PasswordHash: hash})
		if err != nil {
			return u, err
		}
		if err := st.MarkVerified(ctx, u.ID); err != nil {
			return u, err
		}
		m, err := st.CreateMembership(ctx, t.ID, u.ID, unit, role)
		if err != nil {
			return u, err
		}
		if status != "pending" {
			if _, err := st.DecideMembership(ctx, t.ID, m.ID, u.ID, status, ""); err != nil {
				return u, err
			}
		}
		if admin {
			return u, st.SetMemberAdmin(ctx, t.ID, u.ID, true)
		}
		return u, nil
	}
	anna, err := mk("admin@example.com", "Anna", "Wiśniewska", "4", "owner", "approved", true)
	if err != nil {
		return err
	}
	jan, err := mk("jan@example.com", "Jan", "Kowalski", "12", "both", "approved", false)
	if err != nil {
		return err
	}
	piotr, err := mk("piotr@example.com", "Piotr", "Sowa", "27", "resident", "approved", false)
	if err != nil {
		return err
	}
	if _, err := mk("ewa@example.com", "Ewa", "Nowak", "31", "resident", "pending", false); err != nil {
		return err
	}
	if _, err := mk("tomasz@example.com", "Tomasz", "Zieliński", "58", "owner", "pending", false); err != nil {
		return err
	}
	now := st.Now()
	roof, first, err := st.CreateIssue(ctx, t.ID, jan, "Cieknący dach nad klatką B", "usterka", "all",
		"Po ostatnich opadach przez sufit na 4. piętrze klatki B kapie woda, przy oknie na półpiętrze. Plama się powiększa, tynk zaczyna odpadać.\n\nProszę o przegląd dachu i informację, kiedy będzie możliwy.", now)
	if err != nil {
		return err
	}
	if _, err := st.SendMessage(ctx, t.ID, roof.ID, first.ID, store.OutMail{To: "zarzadca@example.com", FromName: "Domofon (dev-seed)",
		Subject: "[Słowackiego 2 #1] Cieknący dach nad klatką B", Body: first.Body, MessageID: "<dev-seed-1@domofon.test>"}); err != nil {
		return err
	}
	if err := st.SetSupport(ctx, roof.ID, piotr.ID, true); err != nil {
		return err
	}
	if _, err := st.AddEntry(ctx, t.ID, roof.ID, "comment", piotr.ID, piotr.ShortName(), "U mnie na 5. piętrze też widać zaciek w rogu korytarza, od strony windy."); err != nil {
		return err
	}
	if _, err := st.AddEntry(ctx, t.ID, roof.ID, "manager_reply", 0, "Robert Gibała (zarządca)", "Dzień dobry, dekarz będzie na miejscu w poniedziałek 22.12 między 9 a 12. Prosimy o udostępnienie wyjścia na dach przez klatkę B; klucz będzie u gospodarza budynku."); err != nil {
		return err
	}
	// due now: the server sends them (to the log, without SMTP) right after start
	if _, _, err := st.CreateIssue(ctx, t.ID, piotr, "Nie domyka się brama garażowa", "bezpieczenstwo", "all",
		"Brama zatrzymuje się w połowie i wraca. Od dwóch nocy garaż stoi otwarty.", now); err != nil {
		return err
	}
	if _, _, err := st.CreateIssue(ctx, t.ID, jan, "Rozliczenie wody za II półrocze", "rozliczenia", "private",
		"Proszę o udostępnienie odczytów podzielników i wyjaśnienie różnicy między licznikiem głównym a sumą lokali.", now); err != nil {
		return err
	}
	// scheduled: neighbours can still support or object
	bikes, msg, err := st.CreateIssue(ctx, t.ID, jan, "Stojaki rowerowe przed klatką A", "inne", "all",
		"Proszę o rozważenie montażu 6 stojaków rowerowych przy wejściu do klatki A. Rowery stoją teraz na klatce schodowej i utrudniają przejście.", now.Add(20*time.Hour))
	if err != nil {
		return err
	}
	if err := st.SetReaction(ctx, t.ID, bikes.ID, msg.ID, piotr.ID, "support", ""); err != nil {
		return err
	}
	if err := st.SetReaction(ctx, t.ID, bikes.ID, msg.ID, anna.ID, "object", "Wolałabym najpierw zapytać na zebraniu wspólnoty o miejsce – przy klatce A jest wąsko."); err != nil {
		return err
	}
	fmt.Printf("seeded /%s; accounts admin@, jan@, piotr@, ewa@ (pending) @example.com, password in cmd/domofon/devseed.go\n", t.Slug)
	return nil
}
