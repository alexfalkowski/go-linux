//go:build linux

package route

import (
	"encoding/binary"
	"math"
	"net/netip"
	"os"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"golang.org/x/sys/unix"
)

// RuleAction preserves a Linux FR_ACT_* policy-routing action.
type RuleAction uint8

// RuleLookup looks up a route in the rule's routing table.
const RuleLookup RuleAction = unix.FR_ACT_TO_TBL

// RuleGoto continues evaluation at a higher numbered rule priority.
const RuleGoto RuleAction = unix.FR_ACT_GOTO

// RuleNOP continues evaluation without a route lookup.
const RuleNOP RuleAction = unix.FR_ACT_NOP

// RuleBlackhole silently discards matching traffic.
const RuleBlackhole RuleAction = unix.FR_ACT_BLACKHOLE

// RuleUnreachable rejects matching traffic as unreachable.
const RuleUnreachable RuleAction = unix.FR_ACT_UNREACHABLE

// RuleProhibit rejects matching traffic as administratively prohibited.
const RuleProhibit RuleAction = unix.FR_ACT_PROHIBIT

// RuleFlags preserves Linux FIB_RULE_* bits, including unknown output values.
type RuleFlags uint32

// RuleInvert inverts the result of the rule's selectors.
const RuleInvert RuleFlags = unix.FIB_RULE_INVERT

// RulePermanent identifies a rule protected from deletion.
const RulePermanent RuleFlags = unix.FIB_RULE_PERMANENT

// RuleUnresolved identifies a goto rule whose target is absent.
const RuleUnresolved RuleFlags = unix.FIB_RULE_UNRESOLVED

// RuleInputDetached identifies an input-interface selector whose device is absent.
const RuleInputDetached RuleFlags = unix.FIB_RULE_IIF_DETACHED

// RuleOutputDetached identifies an output-interface selector whose device is absent.
const RuleOutputDetached RuleFlags = unix.FIB_RULE_OIF_DETACHED

const (
	// fib_rule_hdr is twelve bytes in the Linux 7.0 fib_rules.h UAPI.
	ruleHeaderSize = 12
	// The Linux 7.0 port-mask attribute IDs are absent from x/sys.
	ruleSourcePortMask      = 28 // FRA_SPORT_MASK
	ruleDestinationPortMask = 29 // FRA_DPORT_MASK
)

// ParseRule decodes an IPv4 or IPv6 RTM_NEWRULE or RTM_DELRULE. The attributes
// borrow message.Data. Malformed interpreted fields return netlink.ErrMalformed
// and no record. An absent prefix attribute with length zero is a wildcard.
func ParseRule(message netlink.Message) (Rule, error) {
	wrongType := message.Header.Type != unix.RTM_NEWRULE && message.Header.Type != unix.RTM_DELRULE
	if wrongType || len(message.Data) < ruleHeaderSize {
		return Rule{}, netlink.ErrMalformed
	}

	data := message.Data
	family := Family(data[0])
	if !family.valid() {
		return Rule{}, netlink.ErrMalformed
	}

	attributes, err := nativeAttributes(data[ruleHeaderSize:],
		unix.FRA_SRC, unix.FRA_DST, unix.FRA_TABLE, unix.FRA_PRIORITY, unix.FRA_GOTO,
		unix.FRA_IIFNAME, unix.FRA_OIFNAME, unix.FRA_FWMARK, unix.FRA_FWMASK, unix.FRA_UID_RANGE,
		unix.FRA_PROTOCOL, unix.FRA_IP_PROTO, unix.FRA_SPORT_RANGE, unix.FRA_DPORT_RANGE,
		ruleSourcePortMask, ruleDestinationPortMask)
	if err != nil {
		return Rule{}, err
	}

	rule := Rule{
		Family: family, Action: RuleAction(data[7]), Table: Table(data[4]),
		Flags: RuleFlags(binary.NativeEndian.Uint32(data[8:])), Attributes: attributes,
		Selector: RuleSelector{TOS: data[3]},
	}
	if err := rule.decodeAttributes(data[1], data[2]); err != nil {
		return Rule{}, err
	}
	return rule, nil
}

// RuleUIDRange selects an inclusive range of socket owner UIDs.
type RuleUIDRange struct {
	// Start is the first UID, including zero for root.
	Start uint32
	// End is the last UID.
	End uint32
}

func (r *RuleUIDRange) valid() bool {
	return r == nil || (r.Start <= r.End && r.End < math.MaxUint32)
}

// RulePortRange selects an inclusive range or a masked single transport port.
type RulePortRange struct {
	// Start is the first port. Zero with End and Mask zero omits the selector.
	Start uint16
	// End is the last port, at most 65534. Set it equal to Start for one port.
	End uint16
	// Mask selects bits for a single port. Zero uses the kernel default.
	Mask uint16
}

func (p *RulePortRange) decodeRange(data []byte) error {
	if len(data) != 4 {
		return netlink.ErrMalformed
	}

	p.Start = binary.NativeEndian.Uint16(data)
	p.End = binary.NativeEndian.Uint16(data[2:])
	return nil
}

func (p RulePortRange) valid() bool {
	validRange := p.Start > 0 && p.End >= p.Start && p.End < math.MaxUint16
	validMask := p.Mask == 0 || (p.Start == p.End && p.Start&^p.Mask == 0)
	return p == (RulePortRange{}) || (validRange && validMask)
}

func (p RulePortRange) appendAttributes(attributes []netlink.Attribute, rangeType, maskType netlink.AttributeType) []netlink.Attribute {
	if p.Start != 0 {
		data := binary.NativeEndian.AppendUint16(nil, p.Start)
		data = binary.NativeEndian.AppendUint16(data, p.End)
		attributes = append(attributes, netlink.Attribute{Type: rangeType, Data: data})
	}
	if p.Mask != 0 {
		attributes = append(attributes, netlink.Attribute{Type: maskType, Data: binary.NativeEndian.AppendUint16(nil, p.Mask)})
	}
	return attributes
}

// RuleSelector describes the packet and socket fields tested by a rule.
type RuleSelector struct {
	// UIDRange selects socket owner UIDs. Nil omits it.
	// To add or delete a rule with this selector, the calling thread must be
	// in the user namespace that owns the connection's network namespace.
	// Both endpoints must map to UIDs in that user namespace.
	UIDRange *RuleUIDRange
	// InputInterface selects a device by name. Empty omits it.
	InputInterface string
	// OutputInterface selects a device by name. Empty omits it.
	OutputInterface string
	// Source selects a valid, masked source prefix. The zero prefix omits it.
	Source netip.Prefix
	// Destination selects a valid, masked destination prefix. The zero prefix omits it.
	Destination netip.Prefix
	// Mark is the netfilter mark. Mark and MarkMask zero omit the selector.
	Mark uint32
	// MarkMask selects the mark bits to compare. Zero with nonzero Mark uses all bits.
	MarkMask uint32
	// SourcePorts optionally selects transport source ports.
	SourcePorts RulePortRange
	// DestinationPorts optionally selects transport destination ports.
	DestinationPorts RulePortRange
	// TOS preserves the legacy routing rule header's traffic class selector.
	TOS uint8
	// IPProtocol selects the IP protocol number. Zero omits it.
	IPProtocol uint8
}

func (s *RuleSelector) decodeAttribute(attribute netlink.Attribute) error {
	var err error
	switch attribute.ID() {
	case unix.FRA_IIFNAME:
		s.InputInterface, err = parseRuleInterfaceName(attribute)
	case unix.FRA_OIFNAME:
		s.OutputInterface, err = parseRuleInterfaceName(attribute)
	case unix.FRA_FWMARK:
		s.Mark, err = attribute.Uint32()
	case unix.FRA_FWMASK:
		s.MarkMask, err = attribute.Uint32()
	case unix.FRA_IP_PROTO:
		s.IPProtocol, err = parseByte[uint8](attribute.Data)
	case unix.FRA_UID_RANGE:
		s.UIDRange, err = parseRuleUIDRange(attribute.Data)
	default:
		err = s.decodePortAttribute(attribute)
	}
	return err
}

func (s *RuleSelector) decodePortAttribute(attribute netlink.Attribute) error {
	var err error
	switch attribute.ID() {
	case unix.FRA_SPORT_RANGE:
		err = s.SourcePorts.decodeRange(attribute.Data)
	case unix.FRA_DPORT_RANGE:
		err = s.DestinationPorts.decodeRange(attribute.Data)
	case ruleSourcePortMask:
		s.SourcePorts.Mask, err = attribute.Uint16()
	case ruleDestinationPortMask:
		s.DestinationPorts.Mask, err = attribute.Uint16()
	}
	return err
}

func (s RuleSelector) valid(family Family) bool {
	validPrefixes := validRulePrefix(s.Source, family) && validRulePrefix(s.Destination, family)
	validInterfaces := validOptionalName(s.InputInterface) && validOptionalName(s.OutputInterface)
	validUIDs := s.UIDRange.valid()
	validPorts := s.SourcePorts.valid() && s.DestinationPorts.valid()
	return validPrefixes && validInterfaces && validUIDs && validPorts
}

func (s RuleSelector) appendAttributes(attributes []netlink.Attribute) []netlink.Attribute {
	if s.InputInterface != "" {
		attributes = append(attributes, netlink.Attribute{Type: unix.FRA_IIFNAME, Data: append([]byte(s.InputInterface), 0)})
	}
	if s.OutputInterface != "" {
		attributes = append(attributes, netlink.Attribute{Type: unix.FRA_OIFNAME, Data: append([]byte(s.OutputInterface), 0)})
	}
	if s.Mark != 0 {
		attributes = append(attributes, scalar(unix.FRA_FWMARK, s.Mark))
	}
	if s.MarkMask != 0 {
		attributes = append(attributes, scalar(unix.FRA_FWMASK, s.MarkMask))
	}
	if s.UIDRange != nil {
		data := binary.NativeEndian.AppendUint32(nil, s.UIDRange.Start)
		data = binary.NativeEndian.AppendUint32(data, s.UIDRange.End)
		attributes = append(attributes, netlink.Attribute{Type: unix.FRA_UID_RANGE, Data: data})
	}
	if s.IPProtocol != 0 {
		attributes = append(attributes, netlink.Attribute{Type: unix.FRA_IP_PROTO, Data: []byte{s.IPProtocol}})
	}
	attributes = s.SourcePorts.appendAttributes(attributes, unix.FRA_SPORT_RANGE, ruleSourcePortMask)
	return s.DestinationPorts.appendAttributes(attributes, unix.FRA_DPORT_RANGE, ruleDestinationPortMask)
}

// Rule is an observed policy-routing rule.
type Rule struct {
	// Attributes retains all attributes, including selectors outside the typed API.
	Attributes []netlink.Attribute
	// Selector contains the interpreted selectors.
	Selector RuleSelector
	// Table preserves the full table identifier, including an FRA_TABLE override.
	Table Table
	// Priority preserves the rule preference. Lower priorities run first.
	Priority uint32
	// GotoPriority is the target for RuleGoto.
	GotoPriority uint32
	// Flags preserves the rule's flags, including kernel-derived state.
	Flags RuleFlags
	// Family identifies the IPv4 or IPv6 policy-routing table.
	Family Family
	// Action preserves known and unknown FR_ACT_* values.
	Action RuleAction
	// Protocol is the rule's installer, distinct from Selector.IPProtocol.
	Protocol Protocol
}

func (r *Rule) decodeAttributes(destinationBits, sourceBits uint8) error {
	for _, attribute := range r.Attributes {
		var err error
		switch attribute.ID() {
		case unix.FRA_SRC:
			r.Selector.Source, err = parseRulePrefix(attribute.Data, r.Family, sourceBits)
		case unix.FRA_DST:
			r.Selector.Destination, err = parseRulePrefix(attribute.Data, r.Family, destinationBits)
		default:
			err = r.decodeAttribute(attribute)
		}
		if err != nil {
			return err
		}
	}

	missingSource := sourceBits != 0 && !r.Selector.Source.IsValid()
	missingDestination := destinationBits != 0 && !r.Selector.Destination.IsValid()
	if missingSource || missingDestination {
		return netlink.ErrMalformed
	}
	return nil
}

func (r *Rule) decodeAttribute(attribute netlink.Attribute) error {
	var err error
	switch attribute.ID() {
	case unix.FRA_TABLE:
		var table uint32
		table, err = attribute.Uint32()
		r.Table = Table(table)
	case unix.FRA_PRIORITY:
		r.Priority, err = attribute.Uint32()
	case unix.FRA_GOTO:
		r.GotoPriority, err = attribute.Uint32()
	case unix.FRA_PROTOCOL:
		r.Protocol, err = parseByte[Protocol](attribute.Data)
	default:
		err = r.Selector.decodeAttribute(attribute)
	}
	return err
}

// RuleConfig describes the supported selectors and action of a policy rule.
type RuleConfig struct {
	// Selector contains the desired packet and socket selectors.
	Selector RuleSelector
	// Priority is always sent, including when explicitly selecting priority zero.
	// Use distinct priorities to identify rules reliably on deletion.
	Priority uint32
	// Table is required for RuleLookup and must be zero for other actions.
	Table Table
	// GotoPriority must exceed Priority for RuleGoto and be zero otherwise.
	GotoPriority uint32
	// Flags accepts only RuleInvert.
	Flags RuleFlags
	// Family must be IPv4 or IPv6, even when both prefixes are omitted.
	Family Family
	// Action selects the operation to apply when the rule matches.
	Action RuleAction
	// Protocol optionally identifies the installer. Zero omits the attribute.
	Protocol Protocol
}

func (c RuleConfig) valid() bool {
	return c.Family.valid() && c.Flags&^RuleInvert == 0 && c.validAction() && c.Selector.valid(c.Family)
}

func (c RuleConfig) validAction() bool {
	switch c.Action {
	case RuleLookup:
		return c.Table != 0 && c.GotoPriority == 0
	case RuleGoto:
		return c.Table == 0 && c.GotoPriority > c.Priority
	case RuleNOP, RuleBlackhole, RuleUnreachable, RuleProhibit:
		return c.Table == 0 && c.GotoPriority == 0
	default:
		return false
	}
}

// Rules dumps the policy-routing rules for exactly one IP family in the
// connection's namespace. Failed or interrupted dumps return a nil slice.
func (c *Conn) Rules(family Family) ([]Rule, error) {
	if !family.valid() {
		return nil, os.ErrInvalid
	}

	header := make([]byte, ruleHeaderSize)
	header[0] = byte(family)
	messages, err := c.dump(unix.RTM_GETRULE, header)
	if err != nil {
		return nil, err
	}

	return parseMessages(messages, func(message netlink.Message) (Rule, error) {
		if message.Header.Type != unix.RTM_NEWRULE || len(message.Data) == 0 || Family(message.Data[0]) != family {
			return Rule{}, netlink.ErrUnexpectedReply
		}

		return ParseRule(message)
	})
}

// AddRule requests exclusive creation using the kernel's duplicate predicate.
// Different rules can share a priority. Linux has no atomic rule replacement.
func (c *Conn) AddRule(config RuleConfig) error {
	return c.applyRule(unix.RTM_NEWRULE, netlink.Create|netlink.Exclusive, config)
}

// DeleteRule removes the first rule matching the supplied priority, action and
// supported kernel selectors. Omitted selectors can act as wildcards. Linux
// ignores some properties when matching, including inversion and the goto
// target. Use a distinct priority and the other known selectors.
func (c *Conn) DeleteRule(config RuleConfig) error {
	return c.applyRule(unix.RTM_DELRULE, 0, config)
}

func (c *Conn) applyRule(kind uint16, flags netlink.Flags, config RuleConfig) error {
	if !config.valid() {
		return os.ErrInvalid
	}

	selector := config.Selector

	header := make([]byte, ruleHeaderSize)
	header[0], header[3], header[7] = byte(config.Family), selector.TOS, byte(config.Action)
	binary.NativeEndian.PutUint32(header[8:], uint32(config.Flags))
	attributes := []netlink.Attribute{scalar(unix.FRA_PRIORITY, config.Priority)}
	if config.Table != 0 {
		attributes = append(attributes, scalar(unix.FRA_TABLE, uint32(config.Table)))
	}
	if config.GotoPriority != 0 {
		attributes = append(attributes, scalar(unix.FRA_GOTO, config.GotoPriority))
	}
	if config.Protocol != 0 {
		attributes = append(attributes, netlink.Attribute{Type: unix.FRA_PROTOCOL, Data: []byte{byte(config.Protocol)}})
	}

	if selector.Destination.IsValid() {
		header[1] = byte(selector.Destination.Bits()) //nolint:gosec // A valid prefix has at most 128 bits.
		attributes = append(attributes, netlink.Attribute{Type: unix.FRA_DST, Data: selector.Destination.Addr().AsSlice()})
	}
	if selector.Source.IsValid() {
		header[2] = byte(selector.Source.Bits()) //nolint:gosec // A valid prefix has at most 128 bits.
		attributes = append(attributes, netlink.Attribute{Type: unix.FRA_SRC, Data: selector.Source.Addr().AsSlice()})
	}
	attributes = selector.appendAttributes(attributes)

	data, err := appendAttributes(header, attributes)
	if err != nil {
		return err
	}

	return c.execute(kind, flags, data)
}

func parseRulePrefix(data []byte, family Family, bits uint8) (netip.Prefix, error) {
	address, err := parseIP(data, family)
	if err != nil {
		return netip.Prefix{}, err
	}

	return parsePrefix(address, bits)
}

func parseRuleInterfaceName(attribute netlink.Attribute) (string, error) {
	if len(attribute.Data) > unix.IFNAMSIZ {
		return "", netlink.ErrMalformed
	}

	return attribute.String()
}

func parseRuleUIDRange(data []byte) (*RuleUIDRange, error) {
	if len(data) != 8 {
		return nil, netlink.ErrMalformed
	}

	return &RuleUIDRange{Start: binary.NativeEndian.Uint32(data), End: binary.NativeEndian.Uint32(data[4:])}, nil
}

func validOptionalName(name string) bool {
	return name == "" || validName(name)
}

func validRulePrefix(prefix netip.Prefix, family Family) bool {
	if prefix == (netip.Prefix{}) {
		return true
	}

	return prefix.IsValid() && validIP(prefix.Addr(), family) && prefix == prefix.Masked()
}
