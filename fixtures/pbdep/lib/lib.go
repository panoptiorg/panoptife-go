// Package lib holds a protobuf message in the shape protoc-gen-go writes, and
// look-alikes that are not one.
package lib

import (
	"strconv"

	"example.com/pbdep/lib/proto"
	protoreflect "google.golang.org/protobuf/reflect/protoreflect"
	protoimpl "google.golang.org/protobuf/runtime/protoimpl"
)

// Date is a generated message.
type Date struct {
	state         protoimpl.MessageState
	sizeCache     protoimpl.SizeCache
	unknownFields protoimpl.UnknownFields

	Year int32  `protobuf:"varint,1,opt,name=year,proto3" json:"year,omitempty"`
	Note string `protobuf:"bytes,2,opt,name=note,proto3" json:"note,omitempty"`
}

func (x *Date) ProtoReflect() protoreflect.Message { return nil }

func (x *Date) GetYear() int32 {
	if x != nil {
		return x.Year
	}
	return 0
}

func (x *Date) GetNote() string {
	if x != nil {
		return x.Note
	}
	return ""
}

func (x *Date) String() string {
	return protoimpl.X.MessageStringOf(x)
}

// GetLabel has the getter name but no field Label behind it.
func (x *Date) GetLabel() string { return strconv.Itoa(int(x.Year)) }

// Count is a generated message whose getter does more than read the field.
type Count struct {
	state protoimpl.MessageState

	N int32 `protobuf:"varint,1,opt,name=n,proto3" json:"n,omitempty"`
}

func (x *Count) ProtoReflect() protoreflect.Message { return nil }

func (x *Count) GetN() int32 { return x.N + 1 }

// String of Count is not the generated one.
func (x *Count) String() string { return strconv.Itoa(int(x.N)) }

// Order is a message whose getters the app calls only through an interface.
type Order struct {
	Number string
	Owner  string
}

func (x *Order) ProtoReflect() protoreflect.Message { return nil }

func (x *Order) GetNumber() string {
	if x != nil {
		return x.Number
	}
	return ""
}

// GetOwner is called by nothing.
func (x *Order) GetOwner() string {
	if x != nil {
		return x.Owner
	}
	return ""
}

// Card has an optional field and a oneof.
type Card struct {
	state protoimpl.MessageState

	Pan *string `protobuf:"bytes,1,opt,name=pan,proto3,oneof" json:"pan,omitempty"`
	Day *int32  `protobuf:"varint,2,opt,name=day,proto3,oneof" json:"day,omitempty"`
	Cvv *string `protobuf:"bytes,3,opt,name=cvv,proto3,oneof" json:"cvv,omitempty"`
	// Types that are valid to be assigned to Owner:
	//
	//	*Card_Phone
	//	*Card_Email
	Owner isCard_Owner `protobuf_oneof:"owner"`
}

type isCard_Owner interface{ isCard_Owner() }

type Card_Phone struct {
	Phone string `protobuf:"bytes,4,opt,name=phone,proto3,oneof"`
}

type Card_Email struct {
	Email string `protobuf:"bytes,5,opt,name=email,proto3,oneof"`
}

func (*Card_Phone) isCard_Owner() {}

func (*Card_Email) isCard_Owner() {}

func (x *Card) ProtoReflect() protoreflect.Message { return nil }

func (x *Card) GetPan() string {
	if x != nil && x.Pan != nil {
		return *x.Pan
	}
	return ""
}

func (x *Card) GetDay() int32 {
	if x != nil && x.Day != nil {
		return *x.Day
	}
	return 0
}

// GetCvv is not the generated one.
func (x *Card) GetCvv() string {
	if x != nil && x.Cvv != nil {
		return "***" + (*x.Cvv)[:0]
	}
	return ""
}

func (x *Card) GetOwner() isCard_Owner {
	if x != nil {
		return x.Owner
	}
	return nil
}

func (x *Card) GetPhone() string {
	if x != nil {
		if x, ok := x.Owner.(*Card_Phone); ok {
			return x.Phone
		}
	}
	return ""
}

func (x *Card) GetEmail() string {
	if x, ok := x.GetOwner().(*Card_Email); ok {
		return x.Email
	}
	return ""
}

// Kind is a generated enum.
type Kind int32

func (x Kind) Enum() *Kind {
	p := new(Kind)
	*p = x
	return p
}

func (x Kind) String() string {
	return protoimpl.X.EnumStringOf(x.Descriptor(), protoreflect.EnumNumber(x))
}

func (Kind) Descriptor() protoreflect.EnumDescriptor { return nil }

func (Kind) Type() protoreflect.EnumType { return nil }

func (x Kind) Number() protoreflect.EnumNumber { return protoreflect.EnumNumber(x) }

// Mood is an int32 with a String method but no enum of protoc-gen-go.
type Mood int32

func (m Mood) String() string { return "mood" }

func (m Mood) Number() protoreflect.EnumNumber { return protoreflect.EnumNumber(m) }

// Plain has the getter shape but is no generated message.
type Plain struct{ X string }

func (p *Plain) GetX() string {
	if p != nil {
		return p.X
	}
	return ""
}

// Older is a message of an older generator.
type Older struct {
	Name string
	N    int32
}

func (m *Older) Reset()         { *m = Older{} }
func (m *Older) String() string { return proto.CompactTextString(m) }
func (*Older) ProtoMessage()    {}

func (m *Older) GetName() string {
	if m != nil {
		return m.Name
	}
	return ""
}

func (m *Older) GetN() int32 { return m.N * 2 }

// Helper is no getter.
func Helper(s string) string { return s }
