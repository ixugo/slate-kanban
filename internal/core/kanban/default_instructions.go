package kanban

import (
	"crypto/sha256"
	"fmt"
)

// UpdatedInstruction matches byte-identical built-ins only. User edits win.
func UpdatedInstruction(text string) string {
	switch fmt.Sprintf("%x", sha256.Sum256([]byte(text))) {
	case "398295d00947ccc16d1d4b0f6cc5da7ad48ec3917f92239d5dac6d793e53591e":
		return textsFor("ja").Columns[textReview].Instruction
	case "69b43c731a79db0eabe77b24054f3bcc9b886d97e6d97a58173e0bf4bc862386":
		return textsFor("ja").Columns[textDoing].Instruction
	case "274368168bf69d3ba455de1b378dd317f0a59a865f4cd6646a6132ff2552a881":
		return textsFor("en").Columns[textReview].Instruction
	case "2c555ac6509d0dc6a21f9f16cf2d8d32a3d96ec854188ce52f620949fbc72805":
		return textsFor("en").Columns[textDoing].Instruction
	case "7c86536d94f571dd89b65d0b0939e638f8fc02d8038dbfa4bec18403cca38436":
		return textsFor("zh-TW").Columns[textReview].Instruction
	case "6cdea7db10c5a685686659054a23838021145b28efeab0f60bf9ff5c58272af7":
		return textsFor("zh-TW").Columns[textDoing].Instruction
	case "d8f0c14e9602df10945c8a3a485ea27571e5ca6f137a3eaf365f3deb973be1e4":
		return textsFor("zh-CN").Columns[textReview].Instruction
	case "1598756ba52f8aa52e45e2d24dd7404f3b4f37c58fd24db38ae2d551a160dcef":
		return textsFor("zh-CN").Columns[textDoing].Instruction
	case "1f49cb3833bfea65f624169668c8701924c9c710aed5ae639b08d890141807ae", "b78052b01b8710b2b267f36a0a0b01f202ad91420e7a56b1312458e6e2310cfd":
		return seedDevPrompt
	case "eb1b85a632e6c7b9a39352bc2db662c112038eb03517e193c86a8c85816ae69e", "474e2e8f54ac2b6dfbefaf2ce2d49b3335f6fc66ce4bca5abe9aa17a72b1df93":
		return seedEngineerTexts[seedReview].Prompt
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
