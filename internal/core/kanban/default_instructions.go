package kanban

import (
	"crypto/sha256"
	"fmt"
)

// UpdatedInstruction matches byte-identical built-ins only. User edits win.
func UpdatedInstruction(text string) string {
	switch fmt.Sprintf("%x", sha256.Sum256([]byte(text))) {
	case "bfa00aeecb5162231d67eadc36d57f4704d6fbe04cb7457e9c155c7052a07768":
		return textsFor("zh-CN").Columns[textTodo].Instruction
	case "75ee03e9a7d3dc782e28602f5f8b04e81ba80431102fd61d7510eff81292d42d":
		return textsFor("zh-CN").Columns[textDoing].Instruction
	case "719ca12d1b30f8be6d16e52c1a748c89bce0dc8730459cc05d0fae73b6d759b3", "5e9185e6a902c83884df3032ae0091f0c62098f4a66840dc875b457e219cff44":
		return textsFor("zh-CN").Columns[textReview].Instruction
	case "fa5afc496225088d37021f2527131dc501d4ef7c827e86d7f25925122329ab6c":
		return textsFor("zh-TW").Columns[textTodo].Instruction
	case "b1cae8f49734b93dfa01916bc4a993fba0e0d4307dc86a9dda1f97a0321f1186":
		return textsFor("zh-TW").Columns[textDoing].Instruction
	case "9d30f95b960a6d33a7739d858f55f2020a98df8e9450316e3078b01be831065b", "746b92344672f463e458280185c991716454be8f41d57070575c61aa377f4221":
		return textsFor("zh-TW").Columns[textReview].Instruction
	case "63535be96f70383939fa16ae93135d05e2201269565b4da78692e7c0052310c5":
		return textsFor("en").Columns[textTodo].Instruction
	case "d378f652783cc2852afc4a698a28125c37207f3b29592a6dc2f39842fb7704ae":
		return textsFor("en").Columns[textDoing].Instruction
	case "263c05d153092da6ddb357c441527d2775d3040b709d5e67ed2be42454cc2ec2", "5e8e122c4a5f5870ceacd11ab154d2ca3cafd607002ba0437a728c5fea14af7f":
		return textsFor("en").Columns[textReview].Instruction
	case "77cd1692365a90e181dcf7d74d8c36a682b593f68c15cb54bd9dc09354f8de46":
		return textsFor("ja").Columns[textTodo].Instruction
	case "0a9d072c3e4469cba36855b0a3a49cd572c2fa6b43ddc76e2c04cb5a78462631":
		return textsFor("ja").Columns[textDoing].Instruction
	case "fd3a7e1d57a86ddc35ce2b4a11aeb039d64a4c9c703b893531a29c966d76be24", "34353be31de6843cac7a2ae939a23eca782eee7b1216fd45ce0ce50676ed7766":
		return textsFor("ja").Columns[textReview].Instruction
	}
	return text
}
