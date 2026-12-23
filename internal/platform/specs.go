package platform

import (
	"sort"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// Specs 返回平台领域提供的全部能力（第 10.13 节 P0 子集），按 ID 排序。
// cmd/zeokeel 把它交给 registry.SetPlatform。
func (s *Service) Specs() []contract.CapabilitySpec {
	var out []contract.CapabilitySpec
	for _, group := range [][]contract.CapabilitySpec{s.userSpecs(), s.userLookupSpecs(), s.orgSpecs(), s.groupSpecs(), s.roleSpecs(), s.appSpecs(), s.settingsSpecs(), s.notificationSpecs(), s.confirmationSpecs(), s.mePendingSpecs(), s.meSessionSpecs(), s.appUsageSpecs(), s.consentSpecs(), s.oauthClientSpecs(), s.idpSpecs(), s.auditSpecs(), s.jobSpecs(), s.systemSpecs(), s.preferenceSpecs(), s.uiAppearanceSpecs(), s.webAuthnSpecs(), s.templateSpecs(), s.assistantStatusSpecs(), s.assistantAdminSpecs(), s.aiModelSpecs(), s.handoverSpecs(), s.delegateSpecs(), s.positionSpecs(), s.apiTokenSpecs(), s.todoSpecs(), s.calendarSpecs(), s.companySpecs(), s.deploymentSpecs(), s.billingSpecs(), s.mcpGrantSpecs(), s.skillSpecs(), s.skillMineSpecs(), s.agentTaskSpecs(), s.agentEventsSpecs(), s.personalChatSpecs(), s.assistantConversationSpecs(), s.assistantFeedbackSpecs(), s.assistantCommandRuleSpecs(), s.assistantAutoRuleSpecs(), s.agentGrantSpecs(), s.agentActivitySpecs(), s.agentConversationDeleteSpecs(), s.agentEffectSpecs(), s.assistantFileSpecs(), s.runtimeSpecs(), s.runtimeLimitSpecs(), s.runtimeConcurrencySpecs(), s.toolSkillSpecs(), s.browserSpecs(), s.agentPersonaSpecs(), s.agentMemorySpecs(),
		s.billingReportSpecs(), s.agentReadinessSpecs(), s.assistantSuspensionSpecs(), s.agentRoutineSpecs(), s.permSpecs(), s.assistantWebSpecs(), s.assistantWechatSpecs(), s.kbSpecs(), s.botSpecs(), s.connectorSpecs(), s.enterpriseAppSpecs(), s.loginPasswordSpecs()} {
		out = append(out, group...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Spec 按 ID 返回能力描述。
func (s *Service) Spec(id string) (contract.CapabilitySpec, bool) {
	for _, sp := range s.Specs() {
		if sp.ID == id {
			return sp, true
		}
	}
	return contract.CapabilitySpec{}, false
}
