/*
Copyright 2026 The Rook Authors. All rights reserved.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package health

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseCephDfDetail(t *testing.T) {
	rawJSON := `{
		"stats": {
			"total_bytes": 3298534883328,
			"total_used_raw_bytes": 32212254720,
			"total_avail_bytes": 3266322628608,
			"total_used_raw_ratio": 0.00976
		},
		"pools": [
			{
				"name": "ocs-storagecluster-cephblockpool",
				"id": 1,
				"stats": {
					"stored": 10737418240,
					"stored_raw": 32212254720,
					"max_avail": 1088421903770,
					"percent_used": 0.0098,
					"compress_bytes_used": 4294967296,
					"compress_under_bytes": 8589934592
				}
			},
			{
				"name": "ocs-storagecluster-cephfilesystem-data0",
				"id": 2,
				"stats": {
					"stored": 5368709120,
					"stored_raw": 16106127360,
					"max_avail": 1088421903770,
					"percent_used": 0.0049,
					"compress_bytes_used": 0,
					"compress_under_bytes": 0
				}
			}
		]
	}`

	var df cephDfDetail
	err := json.Unmarshal([]byte(rawJSON), &df)
	require.NoError(t, err)

	assert.Equal(t, int64(3298534883328), df.Stats.TotalBytes)
	assert.Equal(t, int64(32212254720), df.Stats.TotalUsedRawBytes)
	assert.InDelta(t, 0.00976, df.Stats.TotalUsedRawRatio, 0.00001)
	assert.Len(t, df.Pools, 2)

	assert.Equal(t, "ocs-storagecluster-cephblockpool", df.Pools[0].Name)
	assert.Equal(t, int64(10737418240), df.Pools[0].Stats.Stored)
	assert.Equal(t, int64(4294967296), df.Pools[0].Stats.CompressBytesUsed)
	assert.Equal(t, int64(8589934592), df.Pools[0].Stats.CompressUnderBytes)

	assert.Equal(t, "ocs-storagecluster-cephfilesystem-data0", df.Pools[1].Name)
	assert.Equal(t, int64(0), df.Pools[1].Stats.CompressBytesUsed)
}

func TestIsCephCSIProvisioner(t *testing.T) {
	tests := []struct {
		provisioner string
		expected    bool
	}{
		{"openshift-storage.rbd.csi.ceph.com", true},
		{"openshift-storage.cephfs.csi.ceph.com", true},
		{"rbd.csi.ceph.com", true},
		{"cephfs.csi.ceph.com", true},
		{"kubernetes.io/no-provisioner", false},
		{"vpc.block.csi.ibm.io", false},
		{"openshift-storage.noobaa.io/obc", false},
	}
	for _, tt := range tests {
		t.Run(tt.provisioner, func(t *testing.T) {
			assert.Equal(t, tt.expected, isCephCSIProvisioner(tt.provisioner))
		})
	}
}

func TestStorageEfficiencyJSON(t *testing.T) {
	eff := &StorageEfficiency{
		RawCapacity:          3298534883328,
		RawUsed:              32212254720,
		RawAvailable:         3266322628608,
		UsedRatio:            0.00976,
		TotalStored:          16106127360,
		TotalProvisioned:     21474836480,
		ThinProvisionSavings: 5368709120,
		CompressSavings:      4294967296,
		CompressOriginal:     8589934592,
		CompressActual:       4294967296,
		EfficiencyRatio:      1.3,
		Pools: []PoolEfficiency{
			{
				Name:               "blockpool",
				Stored:             10737418240,
				StoredRaw:          32212254720,
				CompressBytesUsed:  4294967296,
				CompressUnderBytes: 8589934592,
				CompressRatio:      2.0,
			},
		},
	}

	data, err := json.MarshalIndent(eff, "", "  ")
	require.NoError(t, err)

	var parsed StorageEfficiency
	err = json.Unmarshal(data, &parsed)
	require.NoError(t, err)

	assert.Equal(t, eff.RawCapacity, parsed.RawCapacity)
	assert.Equal(t, eff.ThinProvisionSavings, parsed.ThinProvisionSavings)
	assert.Equal(t, eff.CompressSavings, parsed.CompressSavings)
	assert.InDelta(t, eff.EfficiencyRatio, parsed.EfficiencyRatio, 0.001)
	assert.Len(t, parsed.Pools, 1)
	assert.InDelta(t, 2.0, parsed.Pools[0].CompressRatio, 0.001)
}
