// SPDX-License-Identifier: Apache-2.0

package fakeserver

import (
	"github.com/amrshadid/nopacs/internal/fault"
)

// covered counts what a hold or a job with validate_only would reach under a
// patient, a study or a series (the deeper labels empty), or in the whole
// tenant when patient is empty, from the fake's catalog rows: the series the
// target holds with their instances and bytes. A target the catalog does not
// hold is the contract's NOT_FOUND.
func (s *Server) covered(tenant, patient, study, series string) (nSeries, instances, bytes int64, err error) {
	s.read.mu.Lock()
	defer s.read.mu.Unlock()
	notHeld := fault.New(fault.NotFound, "the tenant has no such patient, study or series")
	switch {
	case patient == "":
		for _, p := range s.read.patients[tenant] {
			instances += p.GetInstanceCount()
			bytes += p.GetSizeBytes()
		}
		for _, x := range s.read.studies[tenant] {
			nSeries += x.GetSeriesCount()
		}
	case study == "":
		for _, p := range s.read.patients[tenant] {
			if p.GetLabel() == patient {
				instances, bytes = p.GetInstanceCount(), p.GetSizeBytes()
				for _, x := range s.read.studies[tenant] {
					if x.GetPatientLabel() == patient {
						nSeries += x.GetSeriesCount()
					}
				}
				return nSeries, instances, bytes, nil
			}
		}
		return 0, 0, 0, notHeld
	case series == "":
		for _, x := range s.read.studies[tenant] {
			if x.GetPatientLabel() == patient && x.GetLabel() == study {
				return x.GetSeriesCount(), x.GetInstanceCount(), x.GetSizeBytes(), nil
			}
		}
		return 0, 0, 0, notHeld
	default:
		for _, x := range s.read.seriesList[tenant] {
			if x.GetPatientLabel() == patient && x.GetStudyLabel() == study && x.GetLabel() == series {
				return 1, x.GetInstanceCount(), x.GetSizeBytes(), nil
			}
		}
		return 0, 0, 0, notHeld
	}
	return nSeries, instances, bytes, nil
}
