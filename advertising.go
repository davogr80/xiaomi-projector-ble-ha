package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

// Advertising values reproduced from the configuration that was physically
// verified (key delivery and Power shutdown). Only the timeout handling has
// been made explicit; the payloads are byte-identical.
const verifiedAdvDataHex = "02010503ff000006084d4920524303031218040d040500020a00"
const verifiedScanRspHex = "1c09e5b08fe7b1b3e8939de78999e8afade99fb3e981a5e68ea7e599a8"

// Management advertising flags: bit 0 = connectable, bit 13 = honour Timeout,
// bit 14 = honour Interval. The physical trials set 1|1<<14 and also filled the
// timeout field; without bit 13 the kernel ignores that field and applies its
// default (no expiration), so the old "self-expiring advertisement" reading is
// not established. The daemon sets bit 13 and passes Timeout=0 ("no
// expiration", doc/mgmt-protocol.rst) explicitly.
const (
	advFlagConnectable = 1 << 0
	advFlagTimeoutUsed = 1 << 13
	advFlagInterval    = 1 << 14
	advInstance        = byte(1)
)

// extAdvertisingParams builds the 18-byte body of MGMT 0x0054.
func extAdvertisingParams(instance byte, flags uint32, timeout uint16, minInterval, maxInterval uint32, txPower int8) []byte {
	b := make([]byte, 18)
	b[0] = instance
	binary.LittleEndian.PutUint32(b[1:5], flags)
	// b[5:7] Duration stays 0: ignored with a single instance.
	binary.LittleEndian.PutUint16(b[7:9], timeout)
	binary.LittleEndian.PutUint32(b[9:13], minInterval)
	binary.LittleEndian.PutUint32(b[13:17], maxInterval)
	b[17] = byte(txPower)
	return b
}

// daemonAdvertisingParams is the permanent, connectable parameter set.
func daemonAdvertisingParams() []byte {
	return extAdvertisingParams(advInstance,
		uint32(advFlagConnectable|advFlagTimeoutUsed|advFlagInterval),
		0, 64, 64, 127)
}

// legacyAdvertisingParams is the flag set used in the physical trials. The
// kernel ignores the Timeout field in this form (its default is "no
// expiration"), so it is a safe fallback for controllers that reject bit 13.
func legacyAdvertisingParams() []byte {
	return extAdvertisingParams(advInstance,
		uint32(advFlagConnectable|advFlagInterval),
		0, 64, 64, 127)
}

// advertisingData builds the body of MGMT 0x0055: instance, AD length, scan
// response length, AD, scan response.
func advertisingData(ad, scanRsp []byte) []byte {
	if len(ad) > 0xff || len(scanRsp) > 0xff {
		return nil
	}
	out := make([]byte, 0, 3+len(ad)+len(scanRsp))
	out = append(out, advInstance, byte(len(ad)), byte(len(scanRsp)))
	out = append(out, ad...)
	out = append(out, scanRsp...)
	return out
}

// advFingerprint is a short, non-secret identifier of the advertising pair, so
// a field log proves by itself whether the payload changed between runs.
func advFingerprint(ad, scanRsp []byte) string {
	sum := sha256.Sum256(append(append([]byte{}, ad...), scanRsp...))
	return hex.EncodeToString(sum[:4])
}

func verifiedAdvData() []byte { b, _ := hex.DecodeString(verifiedAdvDataHex); return b }
func verifiedScanRsp() []byte { b, _ := hex.DecodeString(verifiedScanRspHex); return b }

// pairingAdvertisement optionally removes the Class of Device AD structure.
func pairingAdvertisement(noCoD bool) (ad, scanRsp []byte) {
	ad, scanRsp = verifiedAdvData(), verifiedScanRsp()
	if noCoD {
		for start := 0; start < len(ad); {
			end := start + 1 + int(ad[start])
			if ad[start+1] == 0x0d {
				ad = append(ad[:start], ad[end:]...)
				break
			}
			start = end
		}
	}
	return ad, scanRsp
}

// advertisingTimeout reports the timeout the daemon requests (0 = none).
func advertisingTimeout(params []byte) uint16 {
	if len(params) != 18 {
		return 0xffff
	}
	return binary.LittleEndian.Uint16(params[7:9])
}

// reconnectAdvertisement is the advertisement used while a bond already
// exists and no commissioning window is open. Android's BleRemoteController
// scan callback (isGoodHogpRc) treats any nearby advertiser that has the Xiaomi
// RC name AND the HOGP service UUID (0x1812) as a remote in pairing mode and
// calls removeBond() when it is already bonded. Dropping the UUID16 list keeps
// the advertisement connectable for the bonded host (it connects by address)
// without matching that rule.
func reconnectAdvertisement() (ad, scanRsp []byte) {
	ad, scanRsp = verifiedAdvData(), verifiedScanRsp()
	for start := 0; start < len(ad); {
		end := start + 1 + int(ad[start])
		if end > len(ad) {
			break
		}
		if ad[start+1] == 0x02 || ad[start+1] == 0x03 {
			ad = append(ad[:start:start], ad[end:]...)
			continue
		}
		start = end
	}
	return ad, scanRsp
}
