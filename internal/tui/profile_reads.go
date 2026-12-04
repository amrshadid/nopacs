// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the reads of the profile screens: a profile's versions
// with where each is in force, one version whole with what it does in plain
// words and the bases a document may name, and an archived instance read
// into memory to try a profile on. The names given to client.Call are the
// commands' own.

// versionRow is one version of a profile as its list holds it: the version
// as listed, and the receivers and rule sets that run it.
type versionRow struct {
	v     *v1.ProfileVersion
	where []string
}

// versionsPage reads a page of a profile's versions and, with the first page,
// where each version is in force: the receivers that name it and the archive
// rules of the rule sets the receivers run. A tenant whose receivers cannot
// be read still shows its versions, with where unknown said once.
func versionsPage(c *ctx, owner, gen int, token, tenant, name string) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "profile versions", func(ctx context.Context) (*v1.ListProfileVersionsResponse, error) {
			return cl.Profiles.ListProfileVersions(ctx, &v1.ListProfileVersionsRequest{Tenant: tenant, Name: name, PageSize: pageSize, PageToken: token})
		})
		if err != nil {
			return failMsg{err}
		}
		where, werr := readInForce(ctx, cl, tenant, name)
		rows := make([]row, 0, len(res.GetVersions()))
		for _, v := range res.GetVersions() {
			in := where[v.GetVersion()]
			cell := strings.Join(in, ", ")
			switch {
			case werr != nil:
				cell = "unknown: the receivers could not be read"
			case cell == "":
				cell = "nowhere"
			}
			by := v.GetCreatedByKeyId()
			if by == "" {
				by = "local operator"
			}
			rows = append(rows, row{cells: []string{strconv.Itoa(int(v.GetVersion())), listTime(v.GetCreateTime(), loc), by, cell, v.GetNote()},
				ref: versionRow{v: v, where: in}})
		}
		return pageMsg{gen: gen, rows: rows, next: res.GetNextPageToken()}
	})
}

// readInForce says where each version of a profile is in force: by version,
// the receivers that de-identify with it and the archive rules of the rule
// set each receiver runs that name it. It reads the receivers' pages up to
// choicePages and one rule set for each receiver that runs one.
func readInForce(ctx context.Context, cl *client.Client, tenant, name string) (map[int32][]string, error) {
	out := map[int32][]string{}
	var running []*v1.Receiver
	token := ""
	for range choicePages {
		res, err := client.Call(ctx, cl, "receiver list", func(ctx context.Context) (*v1.ListReceiversResponse, error) {
			return cl.Receivers.ListReceivers(ctx, &v1.ListReceiversRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		if err != nil {
			return out, err
		}
		for _, r := range res.GetReceivers() {
			if p := r.GetProfile(); p != nil && p.GetName() == name {
				out[p.GetVersion()] = append(out[p.GetVersion()], "receiver "+r.GetName())
			}
			if r.GetRuleSetVersion() > 0 {
				running = append(running, r)
			}
		}
		if token = res.GetNextPageToken(); token == "" {
			break
		}
	}
	for _, r := range running {
		res, err := client.Call(ctx, cl, "route show", func(ctx context.Context) (*v1.GetRuleSetResponse, error) {
			return cl.Routes.GetRuleSet(ctx, &v1.GetRuleSetRequest{Tenant: tenant, Receiver: r.GetName(), Version: r.GetRuleSetVersion()})
		})
		if err != nil {
			return out, err
		}
		for _, ar := range res.GetRuleSet().GetArchiveRules() {
			if p := ar.GetProfile(); p != nil && p.GetName() == name {
				out[p.GetVersion()] = append(out[p.GetVersion()], "rule "+ar.GetName()+" of "+r.GetName()+"@"+strconv.Itoa(int(r.GetRuleSetVersion())))
			}
		}
	}
	return out, nil
}

// versionView is one version whole, as its screen shows it: the version with
// its document and expanded form, what it does in plain words, the bases a
// document may name, and where it is in force.
type versionView struct {
	tenant string
	v      *v1.ProfileVersion
	desc   *v1.DescribeProfileResponse
	bases  []*v1.ProfileBase
	where  []string
	// latest is the profile's latest version, which a new version is stored
	// after.
	latest int32
}

// readVersionView reads a version (0 for the latest) whole: its document and
// expanded form, its description, the bases the server ships and where it
// runs. A masked key is answered a version with text lists without its
// terms, its expanded form and its checksum; the description then refuses
// it, and the screen says why.
func readVersionView(ctx context.Context, cl *client.Client, tenant, name string, version int32) (versionView, error) {
	vv := versionView{tenant: tenant}
	got, err := client.Call(ctx, cl, "profile get", func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
		return cl.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: tenant, Name: name, Version: version, View: v1.ProfileView_PROFILE_VIEW_FULL})
	})
	if err != nil {
		return vv, err
	}
	vv.v, vv.latest = got.GetVersion(), got.GetVersion().GetVersion()
	if version != 0 {
		latest, err := client.Call(ctx, cl, "profile get", func(ctx context.Context) (*v1.GetProfileVersionResponse, error) {
			return cl.Profiles.GetProfileVersion(ctx, &v1.GetProfileVersionRequest{Tenant: tenant, Name: name})
		})
		if err != nil {
			return vv, err
		}
		vv.latest = latest.GetVersion().GetVersion()
	}
	if !vv.v.GetTermsWithheld() {
		vv.desc, err = client.Call(ctx, cl, "profile describe", func(ctx context.Context) (*v1.DescribeProfileResponse, error) {
			return cl.Profiles.DescribeProfile(ctx, &v1.DescribeProfileRequest{Tenant: tenant, Profile: trialProfileOf(profileRefOf(name, vv.v.GetVersion()))})
		})
		if err != nil {
			return vv, err
		}
	}
	bases, err := client.Call(ctx, cl, "profile bases", func(ctx context.Context) (*v1.ListProfileBasesResponse, error) {
		return cl.Profiles.ListProfileBases(ctx, &v1.ListProfileBasesRequest{})
	})
	if err != nil {
		return vv, err
	}
	vv.bases = bases.GetBases()
	where, err := readInForce(ctx, cl, tenant, name)
	if err == nil {
		vv.where = where[vv.v.GetVersion()]
	}
	return vv, nil
}

// readArchived reads one archived instance, named by its catalog path
// "patient/study/series/instance", into memory for a trial: at most the
// trial's bound, its length checked against what the server announced
// before a byte is kept, so an instance too large is refused unread.
func readArchived(ctx context.Context, cl *client.Client, tenant, path string) (*v1.TrialFile, error) {
	parts := strings.Split(path, "/")
	if len(parts) != 4 {
		return nil, fault.New(fault.Invalid, "pick an instance: patient, study, series and instance")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st, err := cl.Data.ReadFiles(ctx, &v1.ReadFilesRequest{Tenant: tenant, PatientLabel: parts[0], StudyLabel: parts[1], SeriesLabel: parts[2], InstanceId: parts[3]})
	if err != nil {
		return nil, cl.StreamError(ctx, "dataset download", err)
	}
	defer func() { _ = st.Close() }()
	var buf []byte
	var want int64 = -1
	for {
		m, err := st.Receive()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, cl.StreamError(ctx, "dataset download", err)
		}
		switch {
		case m.GetFile() != nil:
			if want >= 0 {
				// The one instance asked for is whole: what follows is not it.
				return trialFileOf(path, buf, want)
			}
			want = m.GetFile().GetLength()
			if want < minTrialFileBytes || want > maxTrialFileBytes {
				return nil, fault.New(fault.Invalid, "the instance is "+sizeText(want)+"; a trial takes a file of 1 byte to 3MiB")
			}
			buf = make([]byte, 0, want)
		case m.GetChunk() != nil:
			if want < 0 || int64(len(buf))+int64(len(m.GetChunk().GetData())) > want {
				return nil, fault.New(fault.Internal, "the server sent more bytes than it announced for "+clean(path))
			}
			buf = append(buf, m.GetChunk().GetData()...)
		}
	}
	return trialFileOf(path, buf, want)
}

// trialFileOf is the instance read as a trial's file, once it is whole.
func trialFileOf(path string, buf []byte, want int64) (*v1.TrialFile, error) {
	if want < 0 {
		return nil, fault.New(fault.NotFound, "the catalog holds no such instance: "+clean(path))
	}
	if int64(len(buf)) != want {
		return nil, fault.New(fault.Unavailable, "the instance's bytes stopped before its end; try again")
	}
	return &v1.TrialFile{Name: path, Content: buf}, nil
}
