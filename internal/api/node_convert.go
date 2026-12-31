// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// nodeMask is what UpdateNode's update_mask may name (node.proto,
// UpdateNodeRequest.update_mask).
var nodeMask = maskRules{
	fields: []string{
		string(tenant.FieldNodeReceiver), string(tenant.FieldNodeAssociations), string(tenant.FieldNodeConnectTimeout),
		string(tenant.FieldNodeResponseTimeout), string(tenant.FieldNodeHost), string(tenant.FieldNodePort),
		string(tenant.FieldNodeCalledAETitle), string(tenant.FieldNodeCallingAETitle), string(tenant.FieldNodeDIMSETLS),
		string(tenant.FieldNodeModel), string(tenant.FieldNodeMethod), string(tenant.FieldNodeStoreAETitle),
		string(tenant.FieldNodeURL), string(tenant.FieldNodeAuthentication), string(tenant.FieldNodeUsername),
		string(tenant.FieldNodeHeaderName), string(tenant.FieldNodeCredential), string(tenant.FieldNodeWebTLS),
		string(tenant.FieldNodeAllowIdentified), string(tenant.FieldNodePullWindows), string(tenant.FieldNodePullZone),
		string(tenant.FieldNodeByteRate), string(tenant.FieldNodeStudyRate),
	},
	refused: map[string]string{
		"dimse":                   "names a type's whole message: name its fields one by one",
		"dicomweb":                "names a type's whole message: name its fields one by one",
		"name":                    "is the node's name, which does not change",
		"create_time":             "is answered by the server and cannot be set",
		"update_time":             "is answered by the server and cannot be set",
		"dicomweb.credential_set": "is answered by the server and cannot be set",
	},
}

// nodeModel returns the model a request names, the default for none; an
// Invalid error for a value the contract does not have.
func nodeModel(field string, m v1.NodeModel) (tenant.NodeModel, error) {
	switch m {
	case v1.NodeModel_NODE_MODEL_UNSPECIFIED:
		return tenant.DefaultNodeModel, nil
	case v1.NodeModel_NODE_MODEL_STUDY_ROOT:
		return tenant.NodeStudyRoot, nil
	case v1.NodeModel_NODE_MODEL_PATIENT_ROOT:
		return tenant.NodePatientRoot, nil
	}
	return "", invalid(field, "is STUDY_ROOT or PATIENT_ROOT")
}

// nodeMethod returns the retrieve method a DIMSE node's request names, the
// default for none; WADO is a DICOMweb node's alone.
func nodeMethod(field string, m v1.NodeRetrieveMethod) (tenant.NodeMethod, error) {
	switch m {
	case v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_UNSPECIFIED:
		return tenant.DefaultNodeMethod, nil
	case v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_MOVE:
		return tenant.NodeMove, nil
	case v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET:
		return tenant.NodeGet, nil
	}
	return "", invalid(field, "is MOVE or GET; WADO is a dicomweb node's")
}

// nodeValues returns the values a request's node gives, whatever fields are
// set, for an add, or for tenant.ApplyNode to take the fields a mask names
// from, with the credential apart, unsealed, and whether each duration was
// given. A DICOMweb node's authentication is required to be stated when
// stated is set, as an add does.
func nodeValues(field string, m *v1.Node, stated bool) (n tenant.Node, credential string, connect, response bool, err error) {
	n = tenant.Node{Name: m.GetName(), Receiver: m.GetReceiver(), MaxAssociations: int(m.GetMaxAssociations()), AllowIdentified: m.GetAllowIdentified()}
	if err := setPulling(field, &n, m); err != nil {
		return n, "", false, false, err
	}
	if dm := m.GetDimse(); dm != nil {
		n.Type = tenant.NodeDIMSE
		model, err := nodeModel(field+".dimse.model", dm.GetModel())
		if err != nil {
			return n, "", false, false, err
		}
		method, err := nodeMethod(field+".dimse.method", dm.GetMethod())
		if err != nil {
			return n, "", false, false, err
		}
		n.DIMSE = tenant.DIMSENode{Host: dm.GetHost(), Port: int(dm.GetPort()), CalledAETitle: trimAE(dm.GetCalledAeTitle()),
			CallingAETitle: trimAE(dm.GetCallingAeTitle()), TLS: senderTLS(dm.GetTls()), Model: model, Method: method,
			StoreAETitle: trimAE(dm.GetStoreAeTitle())}
	}
	if wm := m.GetDicomweb(); wm != nil {
		n.Type = tenant.NodeDICOMweb
		auth, err := stowAuthentication(field+".dicomweb.authentication", wm.GetAuthentication())
		if err != nil && stated {
			return n, "", false, false, err
		}
		n.Web = tenant.WebNode{URL: wm.GetUrl(), Authentication: auth, Username: wm.GetUsername(), HeaderName: wm.GetHeaderName(),
			TLS: senderTLS(wm.GetTls())}
		credential = wm.GetCredential()
	}
	if n.ConnectTimeout, connect, err = wholeSeconds(field+".connect_timeout", m.GetConnectTimeout()); err != nil {
		return n, "", false, false, err
	}
	if n.ResponseTimeout, response, err = wholeSeconds(field+".response_timeout", m.GetResponseTimeout()); err != nil {
		return n, "", false, false, err
	}
	return n, credential, connect, response, nil
}

// nodeFromRequest returns the node a CreateNode request gives, with the
// contract's defaults filled in, and its credential, unsealed, checked by
// every rule that does not depend on what exists or what the installation
// allows. The credential is returned apart and never put in a message.
func nodeFromRequest(field string, m *v1.Node) (tenant.Node, string, error) {
	if m == nil {
		return tenant.Node{}, "", invalid(field, "is required")
	}
	if err := itemName(field+".name", m.GetName()); err != nil {
		return tenant.Node{}, "", err
	}
	if err := itemName(field+".receiver", m.GetReceiver()); err != nil {
		return tenant.Node{}, "", err
	}
	if m.GetDimse() == nil && m.GetDicomweb() == nil {
		return tenant.Node{}, "", invalid(field, "has a type: dimse or dicomweb")
	}
	n, credential, connect, response, err := nodeValues(field, m, true)
	if err != nil {
		return tenant.Node{}, "", err
	}
	if (connect && n.ConnectTimeout == 0) || (response && n.ResponseTimeout == 0) {
		return tenant.Node{}, "", invalid(field, "has a timeout of zero: leave it out for the default")
	}
	n = n.Normalize()
	if err := pullFault(field, n); err != nil {
		return tenant.Node{}, "", err
	}
	check := n
	if n.Type == tenant.NodeDICOMweb {
		switch {
		case n.Web.Authentication == tenant.StowAuthNone && credential != "":
			return tenant.Node{}, "", invalid(field+".dicomweb.credential", "is empty with authentication none")
		case n.Web.Authentication != tenant.StowAuthNone:
			if err := senderCredential(field+".dicomweb.credential", credential); err != nil {
				return tenant.Node{}, "", err
			}
			// A stand-in for the sealed credential, made only once the
			// request is known to be valid.
			check.Web.SealedCredential = []byte{0}
		}
	}
	if err := check.Validate(); err != nil {
		return tenant.Node{}, "", fieldOf(field, err)
	}
	return n, credential, nil
}

// nodeChange returns the values an UpdateNode request gives, refusing a
// duration or max_associations its mask names with no value: such a field
// is not reset to its default.
func nodeChange(m *v1.Node, fields []tenant.NodeField) (tenant.Node, string, error) {
	n, credential, connect, response, err := nodeValues("node", m, false)
	if err != nil {
		return n, "", err
	}
	for _, f := range fields {
		var path string
		switch {
		case f == tenant.FieldNodeAuthentication:
			if _, err := stowAuthentication("node.dicomweb.authentication", m.GetDicomweb().GetAuthentication()); err != nil {
				return n, "", err
			}
			continue
		case f == tenant.FieldNodeAssociations && n.MaxAssociations == 0:
			path = "max_associations"
		case f == tenant.FieldNodeConnectTimeout && !connect:
			path = "connect_timeout"
		case f == tenant.FieldNodeResponseTimeout && !response:
			path = "response_timeout"
		case f == tenant.FieldNodeModel && n.DIMSE.Model == "":
			n.DIMSE.Model = tenant.NodeStudyRoot
			continue
		case f == tenant.FieldNodeMethod && n.DIMSE.Method == "":
			n.DIMSE.Method = tenant.NodeMove
			continue
		default:
			continue
		}
		return n, "", invalid("node."+path, "is named by update_mask and has no value; it is not reset to its default")
	}
	return n, credential, nil
}

// nodeMessage returns a node as the contract writes it, every value stored,
// defaults included, and never its credential: only whether one is held.
func nodeMessage(n tenant.Node) *v1.Node {
	m := &v1.Node{
		Name: n.Name, Receiver: n.Receiver, MaxAssociations: int32(n.MaxAssociations), //nolint:gosec // G115: 1 to 16.
		ConnectTimeout: seconds(n.ConnectTimeout), ResponseTimeout: seconds(n.ResponseTimeout),
		CreateTime: timestamp(n.Created), UpdateTime: timestamp(n.Updated), Etag: tenant.ETag(n.Updated), AllowIdentified: n.AllowIdentified,
		PullWindows: pullWindowMessages(n.PullWindows), PullTimeZone: n.PullZone, MaxBytesPerSecond: n.MaxBytesPerSecond,
		MaxStudiesPerHour: int32(n.MaxStudiesPerHour), //nolint:gosec // G115: 0 to 10000.
	}
	switch n.Type {
	case tenant.NodeDIMSE:
		m.Type = &v1.Node_Dimse{Dimse: &v1.DimseNode{
			Host: n.DIMSE.Host, Port: int32(n.DIMSE.Port), CalledAeTitle: n.DIMSE.CalledAETitle, //nolint:gosec // G115: a port, 1 to 65535.
			CallingAeTitle: n.DIMSE.CallingAETitle, Tls: senderTLSMessage(n.DIMSE.TLS),
			Model:        enumOf[v1.NodeModel](v1.NodeModel_value, "NODE_MODEL_", string(n.DIMSE.Model)),
			Method:       methodMessage(n.DIMSE.Method),
			StoreAeTitle: n.DIMSE.StoreAETitle,
		}}
	case tenant.NodeDICOMweb:
		m.Type = &v1.Node_Dicomweb{Dicomweb: &v1.DicomwebNode{
			Url:            n.Web.URL,
			Authentication: enumOf[v1.StowAuthentication](v1.StowAuthentication_value, "STOW_AUTHENTICATION_", string(n.Web.Authentication)),
			Username:       n.Web.Username, HeaderName: n.Web.HeaderName, CredentialSet: n.Web.CredentialSet, Tls: senderTLSMessage(n.Web.TLS),
		}}
	}
	return m
}

// nodeFor returns n as the contract writes it for the caller of d: a
// DICOMweb node's URL whole, or its origin only (peerURLFor).
func nodeFor(d access.Decision, n tenant.Node) *v1.Node {
	m := nodeMessage(n)
	if w := m.GetDicomweb(); w != nil {
		w.Url, w.UrlWithheld = peerURLFor(d, n.Web.URL)
	}
	return m
}

// nodeForAudit returns n as a change's audit entry compares it: a DICOMweb
// node's URL as its origin and a keyed digest of the rest (auditURL).
func (c *core) nodeForAudit(n tenant.Node) *v1.Node {
	m := nodeMessage(n)
	if w := m.GetDicomweb(); w != nil {
		w.Url = c.auditURL(n.Web.URL)
	}
	return m
}

// methodMessage returns a retrieve method as the contract writes it.
func methodMessage(m tenant.NodeMethod) v1.NodeRetrieveMethod {
	return enumOf[v1.NodeRetrieveMethod](v1.NodeRetrieveMethod_value, "NODE_RETRIEVE_METHOD_", strings.ToUpper(string(m)))
}
