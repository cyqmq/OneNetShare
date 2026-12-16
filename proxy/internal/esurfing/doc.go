// Package esurfing implements the Guangdong Telecom "Tianyi Campus" (ESurfing)
// CCTP client-protocol authentication, derived from EchoPing07/Esurfing-go-webui
// under the Apache License 2.0 and modified for OneNetShare.
//
// It keeps the host's campus-network session alive (network detect -> auth ->
// heartbeat -> session resume), and is independent of the sharing-detection
// layer (DeviceForge / Portal block). Enable it via the proxy config `auth`
// section; see docs/HANDOVER.md appendix B for integration notes and the
// authentication-channel vs. sharing-detection distinction.
package esurfing
