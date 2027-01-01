// Generated from api/openapi.json by web/scripts/gen-api-paths.mjs (make gen). Do not edit by hand.
import type * as og from "./api.gen";

export interface paths {
  "/action-rules": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listActionRuleResponseSuccess["data"];
      error: og.listActionRuleResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createActionRule>[0]>;
      bodyRequired: true;
      data: og.createActionRuleResponseSuccess["data"];
      error: og.createActionRuleResponseError["data"];
    };
  };
  "/action-rules/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getActionRuleResponseSuccess["data"];
      error: og.getActionRuleResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteActionRuleResponseSuccess["data"];
      error: og.deleteActionRuleResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateActionRule>[2]>;
      bodyRequired: true;
      data: og.updateActionRuleResponseSuccess["data"];
      error: og.updateActionRuleResponseError["data"];
    };
  };
  "/action-rules/{namespace}/{name}:optIn": {
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.optInActionRuleResponseSuccess["data"];
      error: og.optInActionRuleResponseError["data"];
    };
  };
  "/action-rules/{namespace}/{name}:optOut": {
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.optOutActionRuleResponseSuccess["data"];
      error: og.optOutActionRuleResponseError["data"];
    };
  };
  "/alarms": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listAlarms>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listAlarmsResponseSuccess["data"];
      error: og.listAlarmsResponseError["data"];
    };
  };
  "/approvals": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listApprovals>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listApprovalsResponseSuccess["data"];
      error: og.listApprovalsResponseError["data"];
    };
  };
  "/approvals:approve": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.approveApprovals>[0]>;
      bodyRequired: true;
      data: og.approveApprovalsResponseSuccess["data"];
      error: og.approveApprovalsResponseError["data"];
    };
  };
  "/approvals:reject": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.rejectApprovals>[0]>;
      bodyRequired: true;
      data: og.rejectApprovalsResponseSuccess["data"];
      error: og.rejectApprovalsResponseError["data"];
    };
  };
  "/assistant/conversations": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listAssistantConversationsResponseSuccess["data"];
      error: og.listAssistantConversationsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createAssistantConversation>[0]>;
      bodyRequired: false;
      data: og.createAssistantConversationResponseSuccess["data"];
      error: og.createAssistantConversationResponseError["data"];
    };
  };
  "/assistant/conversations/{name}": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getAssistantConversationResponseSuccess["data"];
      error: og.getAssistantConversationResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteAssistantConversationResponseSuccess["data"];
      error: og.deleteAssistantConversationResponseError["data"];
    };
  };
  "/assistant/conversations/{name}:append": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.appendAssistantConversation>[1]>;
      bodyRequired: true;
      data: og.appendAssistantConversationResponseSuccess["data"];
      error: og.appendAssistantConversationResponseError["data"];
    };
  };
  "/assistant/conversations/{name}:run": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.runAssistantConversation>[1]>;
      bodyRequired: true;
      data: og.runAssistantConversationResponseSuccess["data"];
      error: og.runAssistantConversationResponseError["data"];
    };
  };
  "/audit-log": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listAuditLog>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listAuditLogResponseSuccess["data"];
      error: og.listAuditLogResponseError["data"];
    };
  };
  "/auth/guest": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.guestSignInResponseSuccess["data"];
      error: og.guestSignInResponseError["data"];
    };
  };
  "/auth/login": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.login>[0]>;
      bodyRequired: true;
      data: og.loginResponseSuccess["data"];
      error: og.loginResponseError["data"];
    };
  };
  "/auth/logout": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.logoutResponseSuccess["data"];
      error: og.logoutResponseError["data"];
    };
  };
  "/auth/me": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getAuthMeResponseSuccess["data"];
      error: og.getAuthMeResponseError["data"];
    };
    patch: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.updateAuthMe>[0]>;
      bodyRequired: true;
      data: og.updateAuthMeResponseSuccess["data"];
      error: og.updateAuthMeResponseError["data"];
    };
  };
  "/auth/me/action-rules": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listAuthMeActionRulesResponseSuccess["data"];
      error: og.listAuthMeActionRulesResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createAuthMeActionRule>[0]>;
      bodyRequired: true;
      data: og.createAuthMeActionRuleResponseSuccess["data"];
      error: og.createAuthMeActionRuleResponseError["data"];
    };
  };
  "/auth/me/action-rules/{name}": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getAuthMeActionRuleResponseSuccess["data"];
      error: og.getAuthMeActionRuleResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteAuthMeActionRuleResponseSuccess["data"];
      error: og.deleteAuthMeActionRuleResponseError["data"];
    };
    patch: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateAuthMeActionRule>[1]>;
      bodyRequired: true;
      data: og.updateAuthMeActionRuleResponseSuccess["data"];
      error: og.updateAuthMeActionRuleResponseError["data"];
    };
  };
  "/auth/me/action-rules/{name}:test": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.testAuthMeActionRule>[1]>;
      bodyRequired: false;
      data: og.testAuthMeActionRuleResponseSuccess["data"];
      error: og.testAuthMeActionRuleResponseError["data"];
    };
  };
  "/auth/me/action-rules:testDraft": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.testAuthMeActionRulesDraft>[0]>;
      bodyRequired: false;
      data: og.testAuthMeActionRulesDraftResponseSuccess["data"];
      error: og.testAuthMeActionRulesDraftResponseError["data"];
    };
  };
  "/auth/me/agent-policy": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getAuthMeAgentPolicyResponseSuccess["data"];
      error: og.getAuthMeAgentPolicyResponseError["data"];
    };
  };
  "/auth/me/avatar": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getAuthMeAvatarResponseSuccess["data"];
      error: og.getAuthMeAvatarResponseError["data"];
    };
  };
  "/auth/me/identity-links": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listAuthMeIdentityLinksResponseSuccess["data"];
      error: og.listAuthMeIdentityLinksResponseError["data"];
    };
  };
  "/auth/me/identity-links/{link}:unlink": {
    post: {
      path: { "link": string };
      query: never;
      body: NonNullable<Parameters<typeof og.unlinkAuthMeIdentityLink>[1]>;
      bodyRequired: true;
      data: og.unlinkAuthMeIdentityLinkResponseSuccess["data"];
      error: og.unlinkAuthMeIdentityLinkResponseError["data"];
    };
  };
  "/auth/me/identity-links:start": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.startAuthMeIdentityLink>[0]>;
      bodyRequired: true;
      data: og.startAuthMeIdentityLinkResponseSuccess["data"];
      error: og.startAuthMeIdentityLinkResponseError["data"];
    };
  };
  "/auth/me/notifications": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listAuthMeNotifications>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listAuthMeNotificationsResponseSuccess["data"];
      error: og.listAuthMeNotificationsResponseError["data"];
    };
  };
  "/auth/me/notifications/{id}:markRead": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.markReadAuthMeNotificationResponseSuccess["data"];
      error: og.markReadAuthMeNotificationResponseError["data"];
    };
  };
  "/auth/me/notifications:markAllRead": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.markAllReadAuthMeNotificationsResponseSuccess["data"];
      error: og.markAllReadAuthMeNotificationsResponseError["data"];
    };
  };
  "/auth/me/sessions": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listAuthMeSessionsResponseSuccess["data"];
      error: og.listAuthMeSessionsResponseError["data"];
    };
  };
  "/auth/me/sessions/{id}:revoke": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.revokeAuthMeSessionResponseSuccess["data"];
      error: og.revokeAuthMeSessionResponseError["data"];
    };
  };
  "/auth/me/sessions:revokeAll": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.revokeAllAuthMeSessions>[0]>;
      bodyRequired: true;
      data: og.revokeAllAuthMeSessionsResponseSuccess["data"];
      error: og.revokeAllAuthMeSessionsResponseError["data"];
    };
  };
  "/auth/me/tokens": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createAuthMeToken>[0]>;
      bodyRequired: true;
      data: og.createAuthMeTokenResponseSuccess["data"];
      error: og.createAuthMeTokenResponseError["data"];
    };
  };
  "/auth/me:changePassword": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.changeAuthMePassword>[0]>;
      bodyRequired: true;
      data: og.changeAuthMePasswordResponseSuccess["data"];
      error: og.changeAuthMePasswordResponseError["data"];
    };
  };
  "/auth/me:removeAvatar": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.removeAuthMeAvatarResponseSuccess["data"];
      error: og.removeAuthMeAvatarResponseError["data"];
    };
  };
  "/auth/me:setAvatar": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.setAuthMeAvatar>[0]>;
      bodyRequired: true;
      data: og.setAuthMeAvatarResponseSuccess["data"];
      error: og.setAuthMeAvatarResponseError["data"];
    };
  };
  "/auth/me:stopImpersonation": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.stopImpersonationResponseSuccess["data"];
      error: og.stopImpersonationResponseError["data"];
    };
  };
  "/auth/oauth-clients/{id}": {
    get: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getOauthClientResponseSuccess["data"];
      error: og.getOauthClientResponseError["data"];
    };
  };
  "/auth/oauth-clients/{id}:authorize": {
    post: {
      path: { "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.authorizeOauthClient>[1]>;
      bodyRequired: true;
      data: og.authorizeOauthClientResponseSuccess["data"];
      error: og.authorizeOauthClientResponseError["data"];
    };
  };
  "/auth/status": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getAuthStatusResponseSuccess["data"];
      error: og.getAuthStatusResponseError["data"];
    };
  };
  "/calc-rules": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listCalcRuleResponseSuccess["data"];
      error: og.listCalcRuleResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createCalcRule>[0]>;
      bodyRequired: true;
      data: og.createCalcRuleResponseSuccess["data"];
      error: og.createCalcRuleResponseError["data"];
    };
  };
  "/calc-rules/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getCalcRuleResponseSuccess["data"];
      error: og.getCalcRuleResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteCalcRuleResponseSuccess["data"];
      error: og.deleteCalcRuleResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateCalcRule>[2]>;
      bodyRequired: true;
      data: og.updateCalcRuleResponseSuccess["data"];
      error: og.updateCalcRuleResponseError["data"];
    };
  };
  "/calc-rules/{namespace}/{name}/bindings": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listCalcRuleBindingResponseSuccess["data"];
      error: og.listCalcRuleBindingResponseError["data"];
    };
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createCalcRuleBinding>[2]>;
      bodyRequired: true;
      data: og.createCalcRuleBindingResponseSuccess["data"];
      error: og.createCalcRuleBindingResponseError["data"];
    };
  };
  "/calc-rules/{namespace}/{name}/bindings/{binding}": {
    delete: {
      path: { "namespace": string; "name": string; "binding": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteCalcRuleBindingResponseSuccess["data"];
      error: og.deleteCalcRuleBindingResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string; "binding": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateCalcRuleBinding>[3]>;
      bodyRequired: true;
      data: og.updateCalcRuleBindingResponseSuccess["data"];
      error: og.updateCalcRuleBindingResponseError["data"];
    };
  };
  "/calc-rules/{namespace}/{name}/state": {
    get: {
      path: { "namespace": string; "name": string };
      query: NonNullable<Parameters<typeof og.getCalcRuleState>[2]>;
      body: never;
      bodyRequired: false;
      data: og.getCalcRuleStateResponseSuccess["data"];
      error: og.getCalcRuleStateResponseError["data"];
    };
  };
  "/calc-rules/{namespace}/{name}:rename": {
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameCalcRule>[2]>;
      bodyRequired: true;
      data: og.renameCalcRuleResponseSuccess["data"];
      error: og.renameCalcRuleResponseError["data"];
    };
  };
  "/calc-rules:preview": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.previewCalcRule>[0]>;
      bodyRequired: true;
      data: og.previewCalcRuleResponseSuccess["data"];
      error: og.previewCalcRuleResponseError["data"];
    };
  };
  "/command-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listCommandTypeResponseSuccess["data"];
      error: og.listCommandTypeResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createCommandType>[0]>;
      bodyRequired: true;
      data: og.createCommandTypeResponseSuccess["data"];
      error: og.createCommandTypeResponseError["data"];
    };
  };
  "/command-types/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getCommandTypeResponseSuccess["data"];
      error: og.getCommandTypeResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteCommandTypeResponseSuccess["data"];
      error: og.deleteCommandTypeResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateCommandType>[2]>;
      bodyRequired: true;
      data: og.updateCommandTypeResponseSuccess["data"];
      error: og.updateCommandTypeResponseError["data"];
    };
  };
  "/component-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listComponentTypesResponseSuccess["data"];
      error: og.listComponentTypesResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createComponentType>[0]>;
      bodyRequired: true;
      data: og.createComponentTypeResponseSuccess["data"];
      error: og.createComponentTypeResponseError["data"];
    };
  };
  "/component-types/{namespace}/{id}": {
    delete: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteComponentTypeResponseSuccess["data"];
      error: og.deleteComponentTypeResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateComponentType>[2]>;
      bodyRequired: true;
      data: og.updateComponentTypeResponseSuccess["data"];
      error: og.updateComponentTypeResponseError["data"];
    };
  };
  "/component-types/{namespace}/{id}:restore": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.restoreComponentTypeResponseSuccess["data"];
      error: og.restoreComponentTypeResponseError["data"];
    };
  };
  "/component-types/{namespace}/{id}:restoreDefaults": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.restoreComponentTypeDefaultsResponseSuccess["data"];
      error: og.restoreComponentTypeDefaultsResponseError["data"];
    };
  };
  "/components": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listComponents>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentsResponseSuccess["data"];
      error: og.listComponentsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createComponent>[0]>;
      bodyRequired: true;
      data: og.createComponentResponseSuccess["data"];
      error: og.createComponentResponseError["data"];
    };
  };
  "/components/{name}": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentResponseSuccess["data"];
      error: og.getComponentResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteComponentResponseSuccess["data"];
      error: og.deleteComponentResponseError["data"];
    };
    patch: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateComponent>[1]>;
      bodyRequired: true;
      data: og.updateComponentResponseSuccess["data"];
      error: og.updateComponentResponseError["data"];
    };
  };
  "/components/{name}/alarms": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listComponentAlarms>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentAlarmsResponseSuccess["data"];
      error: og.listComponentAlarmsResponseError["data"];
    };
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.raiseComponentAlarm>[1]>;
      bodyRequired: true;
      data: og.raiseComponentAlarmResponseSuccess["data"];
      error: og.raiseComponentAlarmResponseError["data"];
    };
  };
  "/components/{name}/alarms/{id}": {
    delete: {
      path: { "name": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.clearComponentAlarmResponseSuccess["data"];
      error: og.clearComponentAlarmResponseError["data"];
    };
  };
  "/components/{name}/alarms/{id}:acknowledge": {
    post: {
      path: { "name": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.acknowledgeComponentAlarmResponseSuccess["data"];
      error: og.acknowledgeComponentAlarmResponseError["data"];
    };
  };
  "/components/{name}/alarms/{id}:correlation": {
    get: {
      path: { "name": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentAlarmCorrelationResponseSuccess["data"];
      error: og.getComponentAlarmCorrelationResponseError["data"];
    };
  };
  "/components/{name}/alarms/{id}:snooze": {
    post: {
      path: { "name": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.snoozeComponentAlarm>[2]>;
      bodyRequired: true;
      data: og.snoozeComponentAlarmResponseSuccess["data"];
      error: og.snoozeComponentAlarmResponseError["data"];
    };
  };
  "/components/{name}/alarms/{id}:timeline": {
    get: {
      path: { "name": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentAlarmTimelineResponseSuccess["data"];
      error: og.getComponentAlarmTimelineResponseError["data"];
    };
  };
  "/components/{name}/alarms/{id}:unsnooze": {
    post: {
      path: { "name": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.unsnoozeComponentAlarmResponseSuccess["data"];
      error: og.unsnoozeComponentAlarmResponseError["data"];
    };
  };
  "/components/{name}/calc-rules": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listComponentCalcRulesResponseSuccess["data"];
      error: og.listComponentCalcRulesResponseError["data"];
    };
  };
  "/components/{name}/commands": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listComponentCommands>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentCommandsResponseSuccess["data"];
      error: og.listComponentCommandsResponseError["data"];
    };
  };
  "/components/{name}/commands/{id}": {
    get: {
      path: { "name": string; "id": number };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentCommandResponseSuccess["data"];
      error: og.getComponentCommandResponseError["data"];
    };
  };
  "/components/{name}/commands:issue": {
    post: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.issueComponentCommand>[2]>;
      body: NonNullable<Parameters<typeof og.issueComponentCommand>[1]>;
      bodyRequired: true;
      data: og.issueComponentCommandResponseSuccess["data"];
      error: og.issueComponentCommandResponseError["data"];
    };
  };
  "/components/{name}/dependencies": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listComponentDependenciesResponseSuccess["data"];
      error: og.listComponentDependenciesResponseError["data"];
    };
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createComponentDependency>[1]>;
      bodyRequired: true;
      data: og.createComponentDependencyResponseSuccess["data"];
      error: og.createComponentDependencyResponseError["data"];
    };
  };
  "/components/{name}/dependencies/{kind}/{upstream}": {
    delete: {
      path: { "name": string; "kind": string; "upstream": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteComponentDependencyResponseSuccess["data"];
      error: og.deleteComponentDependencyResponseError["data"];
    };
  };
  "/components/{name}/effective-placement": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.effectivePlacementResponseSuccess["data"];
      error: og.effectivePlacementResponseError["data"];
    };
  };
  "/components/{name}/effective-secrets": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.effectiveSecretsResponseSuccess["data"];
      error: og.effectiveSecretsResponseError["data"];
    };
  };
  "/components/{name}/effective-service-hours": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.effectiveComponentServiceHoursResponseSuccess["data"];
      error: og.effectiveComponentServiceHoursResponseError["data"];
    };
  };
  "/components/{name}/effective-tags": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.effectiveTags>[1]>;
      body: never;
      bodyRequired: false;
      data: og.effectiveTagsResponseSuccess["data"];
      error: og.effectiveTagsResponseError["data"];
    };
  };
  "/components/{name}/effective-variables": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.effectiveVariablesResponseSuccess["data"];
      error: og.effectiveVariablesResponseError["data"];
    };
  };
  "/components/{name}/event-rules": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listComponentEventRulesResponseSuccess["data"];
      error: og.listComponentEventRulesResponseError["data"];
    };
  };
  "/components/{name}/events": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listComponentEvents>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentEventsResponseSuccess["data"];
      error: og.listComponentEventsResponseError["data"];
    };
  };
  "/components/{name}/health": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.getComponentHealth>[1]>;
      body: never;
      bodyRequired: false;
      data: og.getComponentHealthResponseSuccess["data"];
      error: og.getComponentHealthResponseError["data"];
    };
  };
  "/components/{name}/impairment": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentImpairmentResponseSuccess["data"];
      error: og.getComponentImpairmentResponseError["data"];
    };
    put: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setComponentImpairment>[1]>;
      bodyRequired: true;
      data: og.setComponentImpairmentResponseSuccess["data"];
      error: og.setComponentImpairmentResponseError["data"];
    };
  };
  "/components/{name}/instances": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listComponentInstances>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentInstancesResponseSuccess["data"];
      error: og.listComponentInstancesResponseError["data"];
    };
  };
  "/components/{name}/instances/{instance}": {
    delete: {
      path: { "name": string; "instance": string };
      query: NonNullable<Parameters<typeof og.deleteComponentInstance>[2]>;
      body: never;
      bodyRequired: false;
      data: og.deleteComponentInstanceResponseSuccess["data"];
      error: og.deleteComponentInstanceResponseError["data"];
    };
  };
  "/components/{name}/logs": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listComponentLogs>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentLogsResponseSuccess["data"];
      error: og.listComponentLogsResponseError["data"];
    };
  };
  "/components/{name}/memberships": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listComponentMembershipsResponseSuccess["data"];
      error: og.listComponentMembershipsResponseError["data"];
    };
  };
  "/components/{name}/metrics": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listComponentMetricsResponseSuccess["data"];
      error: og.listComponentMetricsResponseError["data"];
    };
  };
  "/components/{name}/metrics/{metric}/samples": {
    get: {
      path: { "name": string; "metric": string };
      query: NonNullable<Parameters<typeof og.listComponentMetricSeries>[2]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentMetricSeriesResponseSuccess["data"];
      error: og.listComponentMetricSeriesResponseError["data"];
    };
  };
  "/components/{name}/outpost-binding": {
    put: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setComponentOutpostBinding>[1]>;
      bodyRequired: true;
      data: og.setComponentOutpostBindingResponseSuccess["data"];
      error: og.setComponentOutpostBindingResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteComponentOutpostBindingResponseSuccess["data"];
      error: og.deleteComponentOutpostBindingResponseError["data"];
    };
  };
  "/components/{name}/ports": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listComponentPortsResponseSuccess["data"];
      error: og.listComponentPortsResponseError["data"];
    };
  };
  "/components/{name}/power": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentPowerResponseSuccess["data"];
      error: og.getComponentPowerResponseError["data"];
    };
  };
  "/components/{name}/properties": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listComponentPropertiesResponseSuccess["data"];
      error: og.listComponentPropertiesResponseError["data"];
    };
  };
  "/components/{name}/properties/{property}": {
    put: {
      path: { "name": string; "property": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setComponentProperty>[2]>;
      bodyRequired: true;
      data: og.setComponentPropertyResponseSuccess["data"];
      error: og.setComponentPropertyResponseError["data"];
    };
    delete: {
      path: { "name": string; "property": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.clearComponentPropertyResponseSuccess["data"];
      error: og.clearComponentPropertyResponseError["data"];
    };
  };
  "/components/{name}/properties/{property}/samples": {
    get: {
      path: { "name": string; "property": string };
      query: NonNullable<Parameters<typeof og.listComponentPropertySeries>[2]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentPropertySeriesResponseSuccess["data"];
      error: og.listComponentPropertySeriesResponseError["data"];
    };
  };
  "/components/{name}/reachability": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentReachabilityResponseSuccess["data"];
      error: og.getComponentReachabilityResponseError["data"];
    };
  };
  "/components/{name}/relationships": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listComponentRelationships>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentRelationshipsResponseSuccess["data"];
      error: og.listComponentRelationshipsResponseError["data"];
    };
  };
  "/components/{name}/reported/events": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listComponentReportedEvents>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentReportedEventsResponseSuccess["data"];
      error: og.listComponentReportedEventsResponseError["data"];
    };
  };
  "/components/{name}/reported/logs": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listComponentReportedLogs>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentReportedLogsResponseSuccess["data"];
      error: og.listComponentReportedLogsResponseError["data"];
    };
  };
  "/components/{name}/reported/values": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listComponentReportedValues>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentReportedValuesResponseSuccess["data"];
      error: og.listComponentReportedValuesResponseError["data"];
    };
  };
  "/components/{name}/simulation": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentSimulationResponseSuccess["data"];
      error: og.getComponentSimulationResponseError["data"];
    };
  };
  "/components/{name}/simulation/meeting": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentSimulationMeetingResponseSuccess["data"];
      error: og.getComponentSimulationMeetingResponseError["data"];
    };
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.startComponentSimulationMeeting>[1]>;
      bodyRequired: true;
      data: og.startComponentSimulationMeetingResponseSuccess["data"];
      error: og.startComponentSimulationMeetingResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.endComponentSimulationMeetingResponseSuccess["data"];
      error: og.endComponentSimulationMeetingResponseError["data"];
    };
    patch: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateComponentSimulationMeeting>[1]>;
      bodyRequired: true;
      data: og.updateComponentSimulationMeetingResponseSuccess["data"];
      error: og.updateComponentSimulationMeetingResponseError["data"];
    };
  };
  "/components/{name}/simulation:fire": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.fireComponentSimulation>[1]>;
      bodyRequired: true;
      data: og.fireComponentSimulationResponseSuccess["data"];
      error: og.fireComponentSimulationResponseError["data"];
    };
  };
  "/components/{name}/unmatched": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listUnmatchedRecordsResponseSuccess["data"];
      error: og.listUnmatchedRecordsResponseError["data"];
    };
  };
  "/components/{name}:listTags": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listComponentTagsResponseSuccess["data"];
      error: og.listComponentTagsResponseError["data"];
    };
  };
  "/components/{name}:move": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.moveComponent>[1]>;
      bodyRequired: true;
      data: og.moveComponentResponseSuccess["data"];
      error: og.moveComponentResponseError["data"];
    };
  };
  "/components/{name}:previewDelete": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.previewDeleteComponentResponseSuccess["data"];
      error: og.previewDeleteComponentResponseError["data"];
    };
  };
  "/components/{name}:removeTag": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.removeComponentTag>[1]>;
      bodyRequired: true;
      data: og.removeComponentTagResponseSuccess["data"];
      error: og.removeComponentTagResponseError["data"];
    };
  };
  "/components/{name}:rename": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameComponent>[1]>;
      bodyRequired: true;
      data: og.renameComponentResponseSuccess["data"];
      error: og.renameComponentResponseError["data"];
    };
  };
  "/components/{name}:resetName": {
    post: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.resetComponentNameResponseSuccess["data"];
      error: og.resetComponentNameResponseError["data"];
    };
  };
  "/components/{name}:setTag": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setComponentTag>[1]>;
      bodyRequired: true;
      data: og.setComponentTagResponseSuccess["data"];
      error: og.setComponentTagResponseError["data"];
    };
  };
  "/components:batchCreate": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.batchCreateComponents>[0]>;
      bodyRequired: true;
      data: og.batchCreateComponentsResponseSuccess["data"];
      error: og.batchCreateComponentsResponseError["data"];
    };
  };
  "/components:checkName": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.checkComponentName>[0]>;
      bodyRequired: true;
      data: og.checkComponentNameResponseSuccess["data"];
      error: og.checkComponentNameResponseError["data"];
    };
  };
  "/components:health": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listComponentHealth>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listComponentHealthResponseSuccess["data"];
      error: og.listComponentHealthResponseError["data"];
    };
  };
  "/components:previewLabels": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.previewComponentLabelsResponseSuccess["data"];
      error: og.previewComponentLabelsResponseError["data"];
    };
  };
  "/components:recomputeLabels": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.recomputeComponentLabelsResponseSuccess["data"];
      error: og.recomputeComponentLabelsResponseError["data"];
    };
  };
  "/components:renderLabel": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.renderComponentLabel>[0]>;
      bodyRequired: true;
      data: og.renderComponentLabelResponseSuccess["data"];
      error: og.renderComponentLabelResponseError["data"];
    };
  };
  "/correlation-rules": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listCorrelationRuleResponseSuccess["data"];
      error: og.listCorrelationRuleResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createCorrelationRule>[0]>;
      bodyRequired: true;
      data: og.createCorrelationRuleResponseSuccess["data"];
      error: og.createCorrelationRuleResponseError["data"];
    };
  };
  "/correlation-rules/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getCorrelationRuleResponseSuccess["data"];
      error: og.getCorrelationRuleResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: NonNullable<Parameters<typeof og.deleteCorrelationRule>[2]>;
      body: never;
      bodyRequired: false;
      data: og.deleteCorrelationRuleResponseSuccess["data"];
      error: og.deleteCorrelationRuleResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateCorrelationRule>[2]>;
      bodyRequired: true;
      data: og.updateCorrelationRuleResponseSuccess["data"];
      error: og.updateCorrelationRuleResponseError["data"];
    };
  };
  "/correlation-rules:preview": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.previewCorrelationRule>[0]>;
      bodyRequired: true;
      data: og.previewCorrelationRuleResponseSuccess["data"];
      error: og.previewCorrelationRuleResponseError["data"];
    };
  };
  "/dashboards": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listDashboardResponseSuccess["data"];
      error: og.listDashboardResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createDashboard>[0]>;
      bodyRequired: true;
      data: og.createDashboardResponseSuccess["data"];
      error: og.createDashboardResponseError["data"];
    };
  };
  "/dashboards/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getDashboardResponseSuccess["data"];
      error: og.getDashboardResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteDashboardResponseSuccess["data"];
      error: og.deleteDashboardResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateDashboard>[2]>;
      bodyRequired: true;
      data: og.updateDashboardResponseSuccess["data"];
      error: og.updateDashboardResponseError["data"];
    };
  };
  "/dashboards/{namespace}/{name}/widgets/{widget}": {
    patch: {
      path: { "namespace": string; "name": string; "widget": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateDashboardWidget>[3]>;
      bodyRequired: true;
      data: og.updateDashboardWidgetResponseSuccess["data"];
      error: og.updateDashboardWidgetResponseError["data"];
    };
  };
  "/drivers": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listDriversResponseSuccess["data"];
      error: og.listDriversResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createDriver>[0]>;
      bodyRequired: true;
      data: og.createDriverResponseSuccess["data"];
      error: og.createDriverResponseError["data"];
    };
  };
  "/drivers/{namespace}/{id}": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getDriverResponseSuccess["data"];
      error: og.getDriverResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteDriverResponseSuccess["data"];
      error: og.deleteDriverResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateDriver>[2]>;
      bodyRequired: true;
      data: og.updateDriverResponseSuccess["data"];
      error: og.updateDriverResponseError["data"];
    };
  };
  "/drivers/{namespace}/{id}:rename": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameDriver>[2]>;
      bodyRequired: true;
      data: og.renameDriverResponseSuccess["data"];
      error: og.renameDriverResponseError["data"];
    };
  };
  "/drivers:preview": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.previewDriver>[0]>;
      bodyRequired: true;
      data: og.previewDriverResponseSuccess["data"];
      error: og.previewDriverResponseError["data"];
    };
  };
  "/drivers:validate": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.validateDriverSpec>[0]>;
      bodyRequired: true;
      data: og.validateDriverSpecResponseSuccess["data"];
      error: og.validateDriverSpecResponseError["data"];
    };
  };
  "/endpoints": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listEndpointsResponseSuccess["data"];
      error: og.listEndpointsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createEndpoint>[0]>;
      bodyRequired: true;
      data: og.createEndpointResponseSuccess["data"];
      error: og.createEndpointResponseError["data"];
    };
  };
  "/endpoints/{endpoint}": {
    get: {
      path: { "endpoint": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getEndpointResponseSuccess["data"];
      error: og.getEndpointResponseError["data"];
    };
    delete: {
      path: { "endpoint": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteEndpointResponseSuccess["data"];
      error: og.deleteEndpointResponseError["data"];
    };
    patch: {
      path: { "endpoint": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateEndpoint>[1]>;
      bodyRequired: true;
      data: og.updateEndpointResponseSuccess["data"];
      error: og.updateEndpointResponseError["data"];
    };
  };
  "/endpoints/{endpoint}/polls/{poll}:run": {
    post: {
      path: { "endpoint": string; "poll": string };
      query: NonNullable<Parameters<typeof og.runEndpointPoll>[2]>;
      body: never;
      bodyRequired: false;
      data: og.runEndpointPollResponseSuccess["data"];
      error: og.runEndpointPollResponseError["data"];
    };
  };
  "/endpoints/{endpoint}:retry": {
    post: {
      path: { "endpoint": string };
      query: never;
      body: NonNullable<Parameters<typeof og.retryEndpoint>[1]>;
      bodyRequired: false;
      data: og.retryEndpointResponseSuccess["data"];
      error: og.retryEndpointResponseError["data"];
    };
  };
  "/endpoints/{endpoint}:rotateToken": {
    post: {
      path: { "endpoint": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.rotateEndpointTokenResponseSuccess["data"];
      error: og.rotateEndpointTokenResponseError["data"];
    };
  };
  "/event-rules": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listEventRuleResponseSuccess["data"];
      error: og.listEventRuleResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createEventRule>[0]>;
      bodyRequired: true;
      data: og.createEventRuleResponseSuccess["data"];
      error: og.createEventRuleResponseError["data"];
    };
  };
  "/event-rules/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getEventRuleResponseSuccess["data"];
      error: og.getEventRuleResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteEventRuleResponseSuccess["data"];
      error: og.deleteEventRuleResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateEventRule>[2]>;
      bodyRequired: true;
      data: og.updateEventRuleResponseSuccess["data"];
      error: og.updateEventRuleResponseError["data"];
    };
  };
  "/event-rules/{namespace}/{name}/bindings": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listEventRuleBindingResponseSuccess["data"];
      error: og.listEventRuleBindingResponseError["data"];
    };
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createEventRuleBinding>[2]>;
      bodyRequired: true;
      data: og.createEventRuleBindingResponseSuccess["data"];
      error: og.createEventRuleBindingResponseError["data"];
    };
  };
  "/event-rules/{namespace}/{name}/bindings/{binding}": {
    delete: {
      path: { "namespace": string; "name": string; "binding": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteEventRuleBindingResponseSuccess["data"];
      error: og.deleteEventRuleBindingResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string; "binding": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateEventRuleBinding>[3]>;
      bodyRequired: true;
      data: og.updateEventRuleBindingResponseSuccess["data"];
      error: og.updateEventRuleBindingResponseError["data"];
    };
  };
  "/event-rules/{namespace}/{name}/state": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getEventRuleStateResponseSuccess["data"];
      error: og.getEventRuleStateResponseError["data"];
    };
  };
  "/event-rules/{namespace}/{name}:rename": {
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameEventRule>[2]>;
      bodyRequired: true;
      data: og.renameEventRuleResponseSuccess["data"];
      error: og.renameEventRuleResponseError["data"];
    };
  };
  "/event-rules:preview": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.previewEventRule>[0]>;
      bodyRequired: true;
      data: og.previewEventRuleResponseSuccess["data"];
      error: og.previewEventRuleResponseError["data"];
    };
  };
  "/event-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listEventTypeResponseSuccess["data"];
      error: og.listEventTypeResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createEventType>[0]>;
      bodyRequired: true;
      data: og.createEventTypeResponseSuccess["data"];
      error: og.createEventTypeResponseError["data"];
    };
  };
  "/event-types/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getEventTypeResponseSuccess["data"];
      error: og.getEventTypeResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteEventTypeResponseSuccess["data"];
      error: og.deleteEventTypeResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateEventType>[2]>;
      bodyRequired: true;
      data: og.updateEventTypeResponseSuccess["data"];
      error: og.updateEventTypeResponseError["data"];
    };
  };
  "/expressions:validate": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.validateExpression>[0]>;
      bodyRequired: true;
      data: og.validateExpressionResponseSuccess["data"];
      error: og.validateExpressionResponseError["data"];
    };
  };
  "/files": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listFilesResponseSuccess["data"];
      error: og.listFilesResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createFile>[0]>;
      bodyRequired: true;
      data: og.createFileResponseSuccess["data"];
      error: og.createFileResponseError["data"];
    };
  };
  "/files/{file}": {
    get: {
      path: { "file": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getFileResponseSuccess["data"];
      error: og.getFileResponseError["data"];
    };
    delete: {
      path: { "file": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteFileResponseSuccess["data"];
      error: og.deleteFileResponseError["data"];
    };
  };
  "/files/{file}:download": {
    get: {
      path: { "file": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.downloadFileResponseSuccess["data"];
      error: og.downloadFileResponseError["data"];
    };
  };
  "/healthz": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getHealthzResponseSuccess["data"];
      error: og.getHealthzResponseError["data"];
    };
  };
  "/lab/calendar": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.getLabCalendar>[0]>;
      body: never;
      bodyRequired: false;
      data: og.getLabCalendarResponseSuccess["data"];
      error: og.getLabCalendarResponseError["data"];
    };
  };
  "/location-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listLocationTypesResponseSuccess["data"];
      error: og.listLocationTypesResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createLocationType>[0]>;
      bodyRequired: true;
      data: og.createLocationTypeResponseSuccess["data"];
      error: og.createLocationTypeResponseError["data"];
    };
  };
  "/location-types/{namespace}/{id}": {
    delete: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteLocationTypeResponseSuccess["data"];
      error: og.deleteLocationTypeResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateLocationType>[2]>;
      bodyRequired: true;
      data: og.updateLocationTypeResponseSuccess["data"];
      error: og.updateLocationTypeResponseError["data"];
    };
  };
  "/location-types/{namespace}/{id}/metrics": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listLocationTypeMetricsResponseSuccess["data"];
      error: og.listLocationTypeMetricsResponseError["data"];
    };
  };
  "/location-types/{namespace}/{id}/metrics/{metric_namespace}/{metric}": {
    put: {
      path: { "namespace": string; "metric_namespace": string; "id": string; "metric": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setLocationTypeMetric>[4]>;
      bodyRequired: true;
      data: og.setLocationTypeMetricResponseSuccess["data"];
      error: og.setLocationTypeMetricResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "metric_namespace": string; "id": string; "metric": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteLocationTypeMetricResponseSuccess["data"];
      error: og.deleteLocationTypeMetricResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "metric_namespace": string; "id": string; "metric": string };
      query: never;
      body: NonNullable<Parameters<typeof og.patchLocationTypeMetric>[4]>;
      bodyRequired: true;
      data: og.patchLocationTypeMetricResponseSuccess["data"];
      error: og.patchLocationTypeMetricResponseError["data"];
    };
  };
  "/location-types/{namespace}/{id}/properties": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listLocationTypePropertiesResponseSuccess["data"];
      error: og.listLocationTypePropertiesResponseError["data"];
    };
  };
  "/location-types/{namespace}/{id}/properties/{property_namespace}/{property}": {
    put: {
      path: { "namespace": string; "property_namespace": string; "id": string; "property": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setLocationTypeProperty>[4]>;
      bodyRequired: true;
      data: og.setLocationTypePropertyResponseSuccess["data"];
      error: og.setLocationTypePropertyResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "property_namespace": string; "id": string; "property": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteLocationTypePropertyResponseSuccess["data"];
      error: og.deleteLocationTypePropertyResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "property_namespace": string; "id": string; "property": string };
      query: never;
      body: NonNullable<Parameters<typeof og.patchLocationTypeProperty>[4]>;
      bodyRequired: true;
      data: og.patchLocationTypePropertyResponseSuccess["data"];
      error: og.patchLocationTypePropertyResponseError["data"];
    };
  };
  "/location-types/{namespace}/{id}:rename": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameLocationType>[2]>;
      bodyRequired: true;
      data: og.renameLocationTypeResponseSuccess["data"];
      error: og.renameLocationTypeResponseError["data"];
    };
  };
  "/location-types/{namespace}/{id}:restore": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.restoreLocationTypeResponseSuccess["data"];
      error: og.restoreLocationTypeResponseError["data"];
    };
  };
  "/location-types/{namespace}/{id}:restoreDefaults": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.restoreLocationTypeDefaultsResponseSuccess["data"];
      error: og.restoreLocationTypeDefaultsResponseError["data"];
    };
  };
  "/locations": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listLocationsResponseSuccess["data"];
      error: og.listLocationsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createLocation>[0]>;
      bodyRequired: true;
      data: og.createLocationResponseSuccess["data"];
      error: og.createLocationResponseError["data"];
    };
  };
  "/locations/{name}": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getLocationResponseSuccess["data"];
      error: og.getLocationResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteLocationResponseSuccess["data"];
      error: og.deleteLocationResponseError["data"];
    };
    patch: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateLocation>[1]>;
      bodyRequired: true;
      data: og.updateLocationResponseSuccess["data"];
      error: og.updateLocationResponseError["data"];
    };
  };
  "/locations/{name}/effective-placement": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.effectiveLocationPlacementResponseSuccess["data"];
      error: og.effectiveLocationPlacementResponseError["data"];
    };
  };
  "/locations/{name}/effective-service-hours": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.effectiveLocationServiceHoursResponseSuccess["data"];
      error: og.effectiveLocationServiceHoursResponseError["data"];
    };
  };
  "/locations/{name}/health": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.getLocationHealth>[1]>;
      body: never;
      bodyRequired: false;
      data: og.getLocationHealthResponseSuccess["data"];
      error: og.getLocationHealthResponseError["data"];
    };
  };
  "/locations/{name}/metrics": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listLocationMetricsResponseSuccess["data"];
      error: og.listLocationMetricsResponseError["data"];
    };
  };
  "/locations/{name}/outpost-binding": {
    put: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setLocationOutpostBinding>[1]>;
      bodyRequired: true;
      data: og.setLocationOutpostBindingResponseSuccess["data"];
      error: og.setLocationOutpostBindingResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteLocationOutpostBindingResponseSuccess["data"];
      error: og.deleteLocationOutpostBindingResponseError["data"];
    };
  };
  "/locations/{name}/properties": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listLocationPropertiesResponseSuccess["data"];
      error: og.listLocationPropertiesResponseError["data"];
    };
  };
  "/locations/{name}/properties/{property}": {
    put: {
      path: { "name": string; "property": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setLocationProperty>[2]>;
      bodyRequired: true;
      data: og.setLocationPropertyResponseSuccess["data"];
      error: og.setLocationPropertyResponseError["data"];
    };
    delete: {
      path: { "name": string; "property": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.clearLocationPropertyResponseSuccess["data"];
      error: og.clearLocationPropertyResponseError["data"];
    };
  };
  "/locations/{name}/service-hours": {
    put: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setLocationServiceHours>[1]>;
      bodyRequired: true;
      data: og.setLocationServiceHoursResponseSuccess["data"];
      error: og.setLocationServiceHoursResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteLocationServiceHoursResponseSuccess["data"];
      error: og.deleteLocationServiceHoursResponseError["data"];
    };
  };
  "/locations/{name}:listTags": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listLocationTagsResponseSuccess["data"];
      error: og.listLocationTagsResponseError["data"];
    };
  };
  "/locations/{name}:move": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.moveLocation>[1]>;
      bodyRequired: true;
      data: og.moveLocationResponseSuccess["data"];
      error: og.moveLocationResponseError["data"];
    };
  };
  "/locations/{name}:removeTag": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.removeLocationTag>[1]>;
      bodyRequired: true;
      data: og.removeLocationTagResponseSuccess["data"];
      error: og.removeLocationTagResponseError["data"];
    };
  };
  "/locations/{name}:rename": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameLocation>[1]>;
      bodyRequired: true;
      data: og.renameLocationResponseSuccess["data"];
      error: og.renameLocationResponseError["data"];
    };
  };
  "/locations/{name}:resetName": {
    post: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.resetLocationNameResponseSuccess["data"];
      error: og.resetLocationNameResponseError["data"];
    };
  };
  "/locations/{name}:setTag": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setLocationTag>[1]>;
      bodyRequired: true;
      data: og.setLocationTagResponseSuccess["data"];
      error: og.setLocationTagResponseError["data"];
    };
  };
  "/locations:batchCreate": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.batchCreateLocations>[0]>;
      bodyRequired: true;
      data: og.batchCreateLocationsResponseSuccess["data"];
      error: og.batchCreateLocationsResponseError["data"];
    };
  };
  "/locations:checkName": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.checkLocationName>[0]>;
      bodyRequired: true;
      data: og.checkLocationNameResponseSuccess["data"];
      error: og.checkLocationNameResponseError["data"];
    };
  };
  "/locations:previewLabels": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.previewLocationLabelsResponseSuccess["data"];
      error: og.previewLocationLabelsResponseError["data"];
    };
  };
  "/locations:recomputeLabels": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.recomputeLocationLabelsResponseSuccess["data"];
      error: og.recomputeLocationLabelsResponseError["data"];
    };
  };
  "/locations:renderLabel": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.renderLocationLabel>[0]>;
      bodyRequired: true;
      data: og.renderLocationLabelResponseSuccess["data"];
      error: og.renderLocationLabelResponseError["data"];
    };
  };
  "/metric-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listMetricTypeResponseSuccess["data"];
      error: og.listMetricTypeResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createMetricType>[0]>;
      bodyRequired: true;
      data: og.createMetricTypeResponseSuccess["data"];
      error: og.createMetricTypeResponseError["data"];
    };
  };
  "/metric-types/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getMetricTypeResponseSuccess["data"];
      error: og.getMetricTypeResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteMetricTypeResponseSuccess["data"];
      error: og.deleteMetricTypeResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateMetricType>[2]>;
      bodyRequired: true;
      data: og.updateMetricTypeResponseSuccess["data"];
      error: og.updateMetricTypeResponseError["data"];
    };
  };
  "/metric-types/{namespace}/{name}:setRetention": {
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setMetricTypeRetention>[2]>;
      bodyRequired: true;
      data: og.setMetricTypeRetentionResponseSuccess["data"];
      error: og.setMetricTypeRetentionResponseError["data"];
    };
  };
  "/notification-targets": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listNotificationTargetResponseSuccess["data"];
      error: og.listNotificationTargetResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createNotificationTarget>[0]>;
      bodyRequired: true;
      data: og.createNotificationTargetResponseSuccess["data"];
      error: og.createNotificationTargetResponseError["data"];
    };
  };
  "/notification-targets/{name}": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getNotificationTargetResponseSuccess["data"];
      error: og.getNotificationTargetResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteNotificationTargetResponseSuccess["data"];
      error: og.deleteNotificationTargetResponseError["data"];
    };
    patch: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateNotificationTarget>[1]>;
      bodyRequired: true;
      data: og.updateNotificationTargetResponseSuccess["data"];
      error: og.updateNotificationTargetResponseError["data"];
    };
  };
  "/notification-targets/{name}:reveal": {
    post: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.revealNotificationTargetResponseSuccess["data"];
      error: og.revealNotificationTargetResponseError["data"];
    };
  };
  "/notification-targets/{name}:test": {
    post: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.testNotificationTargetResponseSuccess["data"];
      error: og.testNotificationTargetResponseError["data"];
    };
  };
  "/notification-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listNotificationTypeResponseSuccess["data"];
      error: og.listNotificationTypeResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createNotificationType>[0]>;
      bodyRequired: true;
      data: og.createNotificationTypeResponseSuccess["data"];
      error: og.createNotificationTypeResponseError["data"];
    };
  };
  "/notification-types/{namespace}/{id}:rename": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameNotificationType>[2]>;
      bodyRequired: true;
      data: og.renameNotificationTypeResponseSuccess["data"];
      error: og.renameNotificationTypeResponseError["data"];
    };
  };
  "/notification-types/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getNotificationTypeResponseSuccess["data"];
      error: og.getNotificationTypeResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteNotificationTypeResponseSuccess["data"];
      error: og.deleteNotificationTypeResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateNotificationType>[2]>;
      bodyRequired: true;
      data: og.updateNotificationTypeResponseSuccess["data"];
      error: og.updateNotificationTypeResponseError["data"];
    };
  };
  "/notification-types/{namespace}/{name}:preview": {
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.previewNotificationType>[2]>;
      bodyRequired: true;
      data: og.previewNotificationTypeResponseSuccess["data"];
      error: og.previewNotificationTypeResponseError["data"];
    };
  };
  "/notifications": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listNotification>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listNotificationResponseSuccess["data"];
      error: og.listNotificationResponseError["data"];
    };
  };
  "/notifications/{id}": {
    get: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getNotificationResponseSuccess["data"];
      error: og.getNotificationResponseError["data"];
    };
  };
  "/notifications/{id}:retry": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.retryNotificationResponseSuccess["data"];
      error: og.retryNotificationResponseError["data"];
    };
  };
  "/outpost-bindings": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listOutpostBindingsResponseSuccess["data"];
      error: og.listOutpostBindingsResponseError["data"];
    };
  };
  "/outposts": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listOutpostsResponseSuccess["data"];
      error: og.listOutpostsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createOutpost>[0]>;
      bodyRequired: true;
      data: og.createOutpostResponseSuccess["data"];
      error: og.createOutpostResponseError["data"];
    };
  };
  "/outposts/{name}": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getOutpostResponseSuccess["data"];
      error: og.getOutpostResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteOutpostResponseSuccess["data"];
      error: og.deleteOutpostResponseError["data"];
    };
    patch: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateOutpost>[1]>;
      bodyRequired: true;
      data: og.updateOutpostResponseSuccess["data"];
      error: og.updateOutpostResponseError["data"];
    };
  };
  "/outposts/{name}/endpoints": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listOutpostEndpointsResponseSuccess["data"];
      error: og.listOutpostEndpointsResponseError["data"];
    };
  };
  "/outposts/{name}/logs": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listOutpostLogsResponseSuccess["data"];
      error: og.listOutpostLogsResponseError["data"];
    };
  };
  "/outposts/{name}/simulation": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getOutpostSimulationResponseSuccess["data"];
      error: og.getOutpostSimulationResponseError["data"];
    };
  };
  "/outposts/{name}/simulation/observation": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getOutpostSimulationObservationResponseSuccess["data"];
      error: og.getOutpostSimulationObservationResponseError["data"];
    };
  };
  "/outposts/{name}:enroll": {
    post: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.enrollOutpostResponseSuccess["data"];
      error: og.enrollOutpostResponseError["data"];
    };
  };
  "/outposts/{name}:listTags": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listOutpostTagsResponseSuccess["data"];
      error: og.listOutpostTagsResponseError["data"];
    };
  };
  "/outposts/{name}:previewDelete": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.previewDeleteOutpostResponseSuccess["data"];
      error: og.previewDeleteOutpostResponseError["data"];
    };
  };
  "/outposts/{name}:removeTag": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.removeOutpostTag>[1]>;
      bodyRequired: true;
      data: og.removeOutpostTagResponseSuccess["data"];
      error: og.removeOutpostTagResponseError["data"];
    };
  };
  "/outposts/{name}:setTag": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setOutpostTag>[1]>;
      bodyRequired: true;
      data: og.setOutpostTagResponseSuccess["data"];
      error: og.setOutpostTagResponseError["data"];
    };
  };
  "/outposts/{outpost}/simulation/components": {
    post: {
      path: { "outpost": string };
      query: never;
      body: NonNullable<Parameters<typeof og.addOutpostSimulationComponent>[1]>;
      bodyRequired: true;
      data: og.addOutpostSimulationComponentResponseSuccess["data"];
      error: og.addOutpostSimulationComponentResponseError["data"];
    };
  };
  "/outposts/{outpost}/simulation/components:plan": {
    get: {
      path: { "outpost": string };
      query: NonNullable<Parameters<typeof og.planOutpostSimulationComponent>[1]>;
      body: never;
      bodyRequired: false;
      data: og.planOutpostSimulationComponentResponseSuccess["data"];
      error: og.planOutpostSimulationComponentResponseError["data"];
    };
  };
  "/outposts/{outpost}/simulation/systems": {
    post: {
      path: { "outpost": string };
      query: never;
      body: NonNullable<Parameters<typeof og.addOutpostSimulationSystem>[1]>;
      bodyRequired: true;
      data: og.addOutpostSimulationSystemResponseSuccess["data"];
      error: og.addOutpostSimulationSystemResponseError["data"];
    };
  };
  "/outposts:claim": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.claimOutpost>[0]>;
      bodyRequired: true;
      data: og.claimOutpostResponseSuccess["data"];
      error: og.claimOutpostResponseError["data"];
    };
  };
  "/platform/capacity": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getPlatformCapacityResponseSuccess["data"];
      error: og.getPlatformCapacityResponseError["data"];
    };
  };
  "/platform/capacity:size": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.sizePlatformCapacity>[0]>;
      bodyRequired: true;
      data: og.sizePlatformCapacityResponseSuccess["data"];
      error: og.sizePlatformCapacityResponseError["data"];
    };
  };
  "/platform/outpost-binding": {
    put: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.setPlatformOutpostBinding>[0]>;
      bodyRequired: true;
      data: og.setPlatformOutpostBindingResponseSuccess["data"];
      error: og.setPlatformOutpostBindingResponseError["data"];
    };
    delete: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deletePlatformOutpostBindingResponseSuccess["data"];
      error: og.deletePlatformOutpostBindingResponseError["data"];
    };
  };
  "/platform/service-hours": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getPlatformServiceHoursResponseSuccess["data"];
      error: og.getPlatformServiceHoursResponseError["data"];
    };
    put: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.setPlatformServiceHours>[0]>;
      bodyRequired: true;
      data: og.setPlatformServiceHoursResponseSuccess["data"];
      error: og.setPlatformServiceHoursResponseError["data"];
    };
  };
  "/products": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listProducts>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listProductsResponseSuccess["data"];
      error: og.listProductsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createProduct>[0]>;
      bodyRequired: true;
      data: og.createProductResponseSuccess["data"];
      error: og.createProductResponseError["data"];
    };
  };
  "/products/{namespace}/{id}": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getProductResponseSuccess["data"];
      error: og.getProductResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteProductResponseSuccess["data"];
      error: og.deleteProductResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateProduct>[2]>;
      bodyRequired: true;
      data: og.updateProductResponseSuccess["data"];
      error: og.updateProductResponseError["data"];
    };
  };
  "/products/{namespace}/{id}/calc-rules": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listProductCalcRulesResponseSuccess["data"];
      error: og.listProductCalcRulesResponseError["data"];
    };
  };
  "/products/{namespace}/{id}/event-rules": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listProductEventRulesResponseSuccess["data"];
      error: og.listProductEventRulesResponseError["data"];
    };
  };
  "/products/{namespace}/{id}/metrics": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listProductMetricsResponseSuccess["data"];
      error: og.listProductMetricsResponseError["data"];
    };
  };
  "/products/{namespace}/{id}/metrics/{metric_namespace}/{metric}": {
    put: {
      path: { "namespace": string; "metric_namespace": string; "id": string; "metric": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setProductMetric>[4]>;
      bodyRequired: true;
      data: og.setProductMetricResponseSuccess["data"];
      error: og.setProductMetricResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "metric_namespace": string; "id": string; "metric": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteProductMetricResponseSuccess["data"];
      error: og.deleteProductMetricResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "metric_namespace": string; "id": string; "metric": string };
      query: never;
      body: NonNullable<Parameters<typeof og.patchProductMetric>[4]>;
      bodyRequired: true;
      data: og.patchProductMetricResponseSuccess["data"];
      error: og.patchProductMetricResponseError["data"];
    };
  };
  "/products/{namespace}/{id}/properties": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listProductPropertiesResponseSuccess["data"];
      error: og.listProductPropertiesResponseError["data"];
    };
  };
  "/products/{namespace}/{id}/properties/{property_namespace}/{property}": {
    put: {
      path: { "namespace": string; "property_namespace": string; "id": string; "property": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setProductProperty>[4]>;
      bodyRequired: true;
      data: og.setProductPropertyResponseSuccess["data"];
      error: og.setProductPropertyResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "property_namespace": string; "id": string; "property": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteProductPropertyResponseSuccess["data"];
      error: og.deleteProductPropertyResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "property_namespace": string; "id": string; "property": string };
      query: never;
      body: NonNullable<Parameters<typeof og.patchProductProperty>[4]>;
      bodyRequired: true;
      data: og.patchProductPropertyResponseSuccess["data"];
      error: og.patchProductPropertyResponseError["data"];
    };
  };
  "/products/{namespace}/{id}:rename": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameProduct>[2]>;
      bodyRequired: true;
      data: og.renameProductResponseSuccess["data"];
      error: og.renameProductResponseError["data"];
    };
  };
  "/property-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listPropertyTypeResponseSuccess["data"];
      error: og.listPropertyTypeResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createPropertyType>[0]>;
      bodyRequired: true;
      data: og.createPropertyTypeResponseSuccess["data"];
      error: og.createPropertyTypeResponseError["data"];
    };
  };
  "/property-types/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getPropertyTypeResponseSuccess["data"];
      error: og.getPropertyTypeResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deletePropertyTypeResponseSuccess["data"];
      error: og.deletePropertyTypeResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updatePropertyType>[2]>;
      bodyRequired: true;
      data: og.updatePropertyTypeResponseSuccess["data"];
      error: og.updatePropertyTypeResponseError["data"];
    };
  };
  "/property-types/{namespace}/{name}:setRetention": {
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setPropertyTypeRetention>[2]>;
      bodyRequired: true;
      data: og.setPropertyTypeRetentionResponseSuccess["data"];
      error: og.setPropertyTypeRetentionResponseError["data"];
    };
  };
  "/relationship-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listRelationshipTypesResponseSuccess["data"];
      error: og.listRelationshipTypesResponseError["data"];
    };
  };
  "/relationships": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listRelationships>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listRelationshipsResponseSuccess["data"];
      error: og.listRelationshipsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createRelationship>[0]>;
      bodyRequired: true;
      data: og.createRelationshipResponseSuccess["data"];
      error: og.createRelationshipResponseError["data"];
    };
  };
  "/relationships/{id}": {
    delete: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteRelationshipResponseSuccess["data"];
      error: og.deleteRelationshipResponseError["data"];
    };
  };
  "/relationships/{id}:purge": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.purgeRelationshipResponseSuccess["data"];
      error: og.purgeRelationshipResponseError["data"];
    };
  };
  "/roles": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listRolesResponseSuccess["data"];
      error: og.listRolesResponseError["data"];
    };
  };
  "/schedules": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listScheduleResponseSuccess["data"];
      error: og.listScheduleResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createSchedule>[0]>;
      bodyRequired: true;
      data: og.createScheduleResponseSuccess["data"];
      error: og.createScheduleResponseError["data"];
    };
  };
  "/schedules/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getScheduleResponseSuccess["data"];
      error: og.getScheduleResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteScheduleResponseSuccess["data"];
      error: og.deleteScheduleResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateSchedule>[2]>;
      bodyRequired: true;
      data: og.updateScheduleResponseSuccess["data"];
      error: og.updateScheduleResponseError["data"];
    };
  };
  "/search": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.search>[0]>;
      body: never;
      bodyRequired: false;
      data: og.searchResponseSuccess["data"];
      error: og.searchResponseError["data"];
    };
  };
  "/secret-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSecretTypesResponseSuccess["data"];
      error: og.listSecretTypesResponseError["data"];
    };
  };
  "/secrets": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSecretsResponseSuccess["data"];
      error: og.listSecretsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createSecret>[0]>;
      bodyRequired: true;
      data: og.createSecretResponseSuccess["data"];
      error: og.createSecretResponseError["data"];
    };
  };
  "/secrets/{secret}": {
    delete: {
      path: { "secret": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSecretResponseSuccess["data"];
      error: og.deleteSecretResponseError["data"];
    };
    patch: {
      path: { "secret": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateSecret>[1]>;
      bodyRequired: true;
      data: og.updateSecretResponseSuccess["data"];
      error: og.updateSecretResponseError["data"];
    };
  };
  "/secrets/{secret}:copy": {
    post: {
      path: { "secret": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.copySecretResponseSuccess["data"];
      error: og.copySecretResponseError["data"];
    };
  };
  "/secrets/{secret}:reveal": {
    post: {
      path: { "secret": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.revealSecretResponseSuccess["data"];
      error: og.revealSecretResponseError["data"];
    };
  };
  "/settings": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSettingsResponseSuccess["data"];
      error: og.getSettingsResponseError["data"];
    };
  };
  "/settings/me": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSettingsMeResponseSuccess["data"];
      error: og.getSettingsMeResponseError["data"];
    };
  };
  "/settings/{namespace}": {
    delete: {
      path: { "namespace": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSettingsNamespaceResponseSuccess["data"];
      error: og.deleteSettingsNamespaceResponseError["data"];
    };
    patch: {
      path: { "namespace": string };
      query: never;
      body: NonNullable<Parameters<typeof og.patchSettingsNamespace>[1]>;
      bodyRequired: true;
      data: og.patchSettingsNamespaceResponseSuccess["data"];
      error: og.patchSettingsNamespaceResponseError["data"];
    };
  };
  "/settings:restoreDefaults": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.restoreSettingsDefaultsResponseSuccess["data"];
      error: og.restoreSettingsDefaultsResponseError["data"];
    };
  };
  "/severity-levels": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSeverityLevelResponseSuccess["data"];
      error: og.listSeverityLevelResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createSeverityLevel>[0]>;
      bodyRequired: true;
      data: og.createSeverityLevelResponseSuccess["data"];
      error: og.createSeverityLevelResponseError["data"];
    };
  };
  "/severity-levels/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSeverityLevelResponseSuccess["data"];
      error: og.getSeverityLevelResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSeverityLevelResponseSuccess["data"];
      error: og.deleteSeverityLevelResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateSeverityLevel>[2]>;
      bodyRequired: true;
      data: og.updateSeverityLevelResponseSuccess["data"];
      error: og.updateSeverityLevelResponseError["data"];
    };
  };
  "/simulation": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSimulationResponseSuccess["data"];
      error: og.getSimulationResponseError["data"];
    };
  };
  "/simulation/profiles": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSimulationProfilesResponseSuccess["data"];
      error: og.listSimulationProfilesResponseError["data"];
    };
  };
  "/simulation/standards/{standard}:plan": {
    get: {
      path: { "standard": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.planSimulationSystemResponseSuccess["data"];
      error: og.planSimulationSystemResponseError["data"];
    };
  };
  "/standards": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listStandardsResponseSuccess["data"];
      error: og.listStandardsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createStandard>[0]>;
      bodyRequired: true;
      data: og.createStandardResponseSuccess["data"];
      error: og.createStandardResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getStandardResponseSuccess["data"];
      error: og.getStandardResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteStandardResponseSuccess["data"];
      error: og.deleteStandardResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateStandard>[2]>;
      bodyRequired: true;
      data: og.updateStandardResponseSuccess["data"];
      error: og.updateStandardResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/connections": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listStandardConnectionsResponseSuccess["data"];
      error: og.listStandardConnectionsResponseError["data"];
    };
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createStandardConnection>[2]>;
      bodyRequired: true;
      data: og.createStandardConnectionResponseSuccess["data"];
      error: og.createStandardConnectionResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/connections/{connection}": {
    delete: {
      path: { "namespace": string; "id": string; "connection": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteStandardConnectionResponseSuccess["data"];
      error: og.deleteStandardConnectionResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "id": string; "connection": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateStandardConnection>[3]>;
      bodyRequired: true;
      data: og.updateStandardConnectionResponseSuccess["data"];
      error: og.updateStandardConnectionResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/metrics": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listStandardMetricsResponseSuccess["data"];
      error: og.listStandardMetricsResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/metrics/{metric_namespace}/{metric}": {
    put: {
      path: { "namespace": string; "metric_namespace": string; "id": string; "metric": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setStandardMetric>[4]>;
      bodyRequired: true;
      data: og.setStandardMetricResponseSuccess["data"];
      error: og.setStandardMetricResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "metric_namespace": string; "id": string; "metric": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteStandardMetricResponseSuccess["data"];
      error: og.deleteStandardMetricResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "metric_namespace": string; "id": string; "metric": string };
      query: never;
      body: NonNullable<Parameters<typeof og.patchStandardMetric>[4]>;
      bodyRequired: true;
      data: og.patchStandardMetricResponseSuccess["data"];
      error: og.patchStandardMetricResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/properties": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listStandardPropertiesResponseSuccess["data"];
      error: og.listStandardPropertiesResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/properties/{property_namespace}/{property}": {
    put: {
      path: { "namespace": string; "property_namespace": string; "id": string; "property": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setStandardProperty>[4]>;
      bodyRequired: true;
      data: og.setStandardPropertyResponseSuccess["data"];
      error: og.setStandardPropertyResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "property_namespace": string; "id": string; "property": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteStandardPropertyResponseSuccess["data"];
      error: og.deleteStandardPropertyResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "property_namespace": string; "id": string; "property": string };
      query: never;
      body: NonNullable<Parameters<typeof og.patchStandardProperty>[4]>;
      bodyRequired: true;
      data: og.patchStandardPropertyResponseSuccess["data"];
      error: og.patchStandardPropertyResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/slots": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listStandardSlotsResponseSuccess["data"];
      error: og.listStandardSlotsResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/slots/{slot}": {
    delete: {
      path: { "namespace": string; "id": string; "slot": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteStandardSlotResponseSuccess["data"];
      error: og.deleteStandardSlotResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "id": string; "slot": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setStandardSlot>[3]>;
      bodyRequired: true;
      data: og.setStandardSlotResponseSuccess["data"];
      error: og.setStandardSlotResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/system-calc-rules": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listStandardSystemCalcRulesResponseSuccess["data"];
      error: og.listStandardSystemCalcRulesResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}/system-event-rules": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listStandardSystemEventRulesResponseSuccess["data"];
      error: og.listStandardSystemEventRulesResponseError["data"];
    };
  };
  "/standards/{namespace}/{id}:rename": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameStandard>[2]>;
      bodyRequired: true;
      data: og.renameStandardResponseSuccess["data"];
      error: og.renameStandardResponseError["data"];
    };
  };
  "/standards:createFromTemplate": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createStandardFromTemplate>[0]>;
      bodyRequired: true;
      data: og.createStandardFromTemplateResponseSuccess["data"];
      error: og.createStandardFromTemplateResponseError["data"];
    };
  };
  "/system-calc-rules": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemCalcRuleResponseSuccess["data"];
      error: og.listSystemCalcRuleResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createSystemCalcRule>[0]>;
      bodyRequired: true;
      data: og.createSystemCalcRuleResponseSuccess["data"];
      error: og.createSystemCalcRuleResponseError["data"];
    };
  };
  "/system-calc-rules/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSystemCalcRuleResponseSuccess["data"];
      error: og.getSystemCalcRuleResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSystemCalcRuleResponseSuccess["data"];
      error: og.deleteSystemCalcRuleResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateSystemCalcRule>[2]>;
      bodyRequired: true;
      data: og.updateSystemCalcRuleResponseSuccess["data"];
      error: og.updateSystemCalcRuleResponseError["data"];
    };
  };
  "/system-calc-rules/{namespace}/{name}/bindings": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemCalcRuleBindingResponseSuccess["data"];
      error: og.listSystemCalcRuleBindingResponseError["data"];
    };
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createSystemCalcRuleBinding>[2]>;
      bodyRequired: true;
      data: og.createSystemCalcRuleBindingResponseSuccess["data"];
      error: og.createSystemCalcRuleBindingResponseError["data"];
    };
  };
  "/system-calc-rules/{namespace}/{name}/bindings/{binding}": {
    delete: {
      path: { "namespace": string; "name": string; "binding": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSystemCalcRuleBindingResponseSuccess["data"];
      error: og.deleteSystemCalcRuleBindingResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string; "binding": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateSystemCalcRuleBinding>[3]>;
      bodyRequired: true;
      data: og.updateSystemCalcRuleBindingResponseSuccess["data"];
      error: og.updateSystemCalcRuleBindingResponseError["data"];
    };
  };
  "/system-calc-rules/{namespace}/{name}/state": {
    get: {
      path: { "namespace": string; "name": string };
      query: NonNullable<Parameters<typeof og.getSystemCalcRuleState>[2]>;
      body: never;
      bodyRequired: false;
      data: og.getSystemCalcRuleStateResponseSuccess["data"];
      error: og.getSystemCalcRuleStateResponseError["data"];
    };
  };
  "/system-calc-rules/{namespace}/{name}:rename": {
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameSystemCalcRule>[2]>;
      bodyRequired: true;
      data: og.renameSystemCalcRuleResponseSuccess["data"];
      error: og.renameSystemCalcRuleResponseError["data"];
    };
  };
  "/system-calc-rules:preview": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.previewSystemCalcRule>[0]>;
      bodyRequired: true;
      data: og.previewSystemCalcRuleResponseSuccess["data"];
      error: og.previewSystemCalcRuleResponseError["data"];
    };
  };
  "/system-event-rules": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemEventRuleResponseSuccess["data"];
      error: og.listSystemEventRuleResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createSystemEventRule>[0]>;
      bodyRequired: true;
      data: og.createSystemEventRuleResponseSuccess["data"];
      error: og.createSystemEventRuleResponseError["data"];
    };
  };
  "/system-event-rules/{namespace}/{name}": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSystemEventRuleResponseSuccess["data"];
      error: og.getSystemEventRuleResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSystemEventRuleResponseSuccess["data"];
      error: og.deleteSystemEventRuleResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateSystemEventRule>[2]>;
      bodyRequired: true;
      data: og.updateSystemEventRuleResponseSuccess["data"];
      error: og.updateSystemEventRuleResponseError["data"];
    };
  };
  "/system-event-rules/{namespace}/{name}/bindings": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemEventRuleBindingResponseSuccess["data"];
      error: og.listSystemEventRuleBindingResponseError["data"];
    };
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createSystemEventRuleBinding>[2]>;
      bodyRequired: true;
      data: og.createSystemEventRuleBindingResponseSuccess["data"];
      error: og.createSystemEventRuleBindingResponseError["data"];
    };
  };
  "/system-event-rules/{namespace}/{name}/bindings/{binding}": {
    delete: {
      path: { "namespace": string; "name": string; "binding": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSystemEventRuleBindingResponseSuccess["data"];
      error: og.deleteSystemEventRuleBindingResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "name": string; "binding": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateSystemEventRuleBinding>[3]>;
      bodyRequired: true;
      data: og.updateSystemEventRuleBindingResponseSuccess["data"];
      error: og.updateSystemEventRuleBindingResponseError["data"];
    };
  };
  "/system-event-rules/{namespace}/{name}/state": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSystemEventRuleStateResponseSuccess["data"];
      error: og.getSystemEventRuleStateResponseError["data"];
    };
  };
  "/system-event-rules/{namespace}/{name}:rename": {
    post: {
      path: { "namespace": string; "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameSystemEventRule>[2]>;
      bodyRequired: true;
      data: og.renameSystemEventRuleResponseSuccess["data"];
      error: og.renameSystemEventRuleResponseError["data"];
    };
  };
  "/system-event-rules:preview": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.previewSystemEventRule>[0]>;
      bodyRequired: true;
      data: og.previewSystemEventRuleResponseSuccess["data"];
      error: og.previewSystemEventRuleResponseError["data"];
    };
  };
  "/system-types": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemTypesResponseSuccess["data"];
      error: og.listSystemTypesResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createSystemType>[0]>;
      bodyRequired: true;
      data: og.createSystemTypeResponseSuccess["data"];
      error: og.createSystemTypeResponseError["data"];
    };
  };
  "/system-types/{namespace}/{id}": {
    delete: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSystemTypeResponseSuccess["data"];
      error: og.deleteSystemTypeResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateSystemType>[2]>;
      bodyRequired: true;
      data: og.updateSystemTypeResponseSuccess["data"];
      error: og.updateSystemTypeResponseError["data"];
    };
  };
  "/systems": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listSystems>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listSystemsResponseSuccess["data"];
      error: og.listSystemsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createSystem>[0]>;
      bodyRequired: true;
      data: og.createSystemResponseSuccess["data"];
      error: og.createSystemResponseError["data"];
    };
  };
  "/systems/{name}": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSystemResponseSuccess["data"];
      error: og.getSystemResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSystemResponseSuccess["data"];
      error: og.deleteSystemResponseError["data"];
    };
    patch: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateSystem>[1]>;
      bodyRequired: true;
      data: og.updateSystemResponseSuccess["data"];
      error: og.updateSystemResponseError["data"];
    };
  };
  "/systems/{name}/alarms": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listSystemAlarms>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listSystemAlarmsResponseSuccess["data"];
      error: og.listSystemAlarmsResponseError["data"];
    };
  };
  "/systems/{name}/alarms/{id}:acknowledge": {
    post: {
      path: { "name": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.acknowledgeSystemAlarmResponseSuccess["data"];
      error: og.acknowledgeSystemAlarmResponseError["data"];
    };
  };
  "/systems/{name}/alarms/{id}:snooze": {
    post: {
      path: { "name": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.snoozeSystemAlarm>[2]>;
      bodyRequired: true;
      data: og.snoozeSystemAlarmResponseSuccess["data"];
      error: og.snoozeSystemAlarmResponseError["data"];
    };
  };
  "/systems/{name}/alarms/{id}:unsnooze": {
    post: {
      path: { "name": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.unsnoozeSystemAlarmResponseSuccess["data"];
      error: og.unsnoozeSystemAlarmResponseError["data"];
    };
  };
  "/systems/{name}/connection-choices/{line}": {
    delete: {
      path: { "name": string; "line": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSystemConnectionChoiceResponseSuccess["data"];
      error: og.deleteSystemConnectionChoiceResponseError["data"];
    };
    patch: {
      path: { "name": string; "line": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setSystemConnectionChoice>[2]>;
      bodyRequired: true;
      data: og.setSystemConnectionChoiceResponseSuccess["data"];
      error: og.setSystemConnectionChoiceResponseError["data"];
    };
  };
  "/systems/{name}/connections": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemConnectionsResponseSuccess["data"];
      error: og.listSystemConnectionsResponseError["data"];
    };
  };
  "/systems/{name}/effective-service-hours": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.effectiveSystemServiceHoursResponseSuccess["data"];
      error: og.effectiveSystemServiceHoursResponseError["data"];
    };
  };
  "/systems/{name}/events": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listSystemEvents>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listSystemEventsResponseSuccess["data"];
      error: og.listSystemEventsResponseError["data"];
    };
  };
  "/systems/{name}/health": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.getSystemHealth>[1]>;
      body: never;
      bodyRequired: false;
      data: og.getSystemHealthResponseSuccess["data"];
      error: og.getSystemHealthResponseError["data"];
    };
  };
  "/systems/{name}/logs": {
    get: {
      path: { "name": string };
      query: NonNullable<Parameters<typeof og.listSystemLogs>[1]>;
      body: never;
      bodyRequired: false;
      data: og.listSystemLogsResponseSuccess["data"];
      error: og.listSystemLogsResponseError["data"];
    };
  };
  "/systems/{name}/member-systems": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listMemberSystemsResponseSuccess["data"];
      error: og.listMemberSystemsResponseError["data"];
    };
  };
  "/systems/{name}/member-systems/{member}": {
    put: {
      path: { "name": string; "member": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.addMemberSystemResponseSuccess["data"];
      error: og.addMemberSystemResponseError["data"];
    };
    delete: {
      path: { "name": string; "member": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.removeMemberSystemResponseSuccess["data"];
      error: og.removeMemberSystemResponseError["data"];
    };
  };
  "/systems/{name}/members": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemMembersResponseSuccess["data"];
      error: og.listSystemMembersResponseError["data"];
    };
  };
  "/systems/{name}/members/{component}": {
    put: {
      path: { "name": string; "component": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.addSystemMemberResponseSuccess["data"];
      error: og.addSystemMemberResponseError["data"];
    };
    delete: {
      path: { "name": string; "component": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.removeSystemMemberResponseSuccess["data"];
      error: og.removeSystemMemberResponseError["data"];
    };
  };
  "/systems/{name}/members/{component}:setPrimary": {
    post: {
      path: { "name": string; "component": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.setPrimaryMemberResponseSuccess["data"];
      error: og.setPrimaryMemberResponseError["data"];
    };
  };
  "/systems/{name}/metrics": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemMetricsResponseSuccess["data"];
      error: og.listSystemMetricsResponseError["data"];
    };
  };
  "/systems/{name}/metrics/{metric}/samples": {
    get: {
      path: { "name": string; "metric": string };
      query: NonNullable<Parameters<typeof og.listSystemMetricSeries>[2]>;
      body: never;
      bodyRequired: false;
      data: og.listSystemMetricSeriesResponseSuccess["data"];
      error: og.listSystemMetricSeriesResponseError["data"];
    };
  };
  "/systems/{name}/properties": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemPropertiesResponseSuccess["data"];
      error: og.listSystemPropertiesResponseError["data"];
    };
  };
  "/systems/{name}/properties/{property}": {
    put: {
      path: { "name": string; "property": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setSystemProperty>[2]>;
      bodyRequired: true;
      data: og.setSystemPropertyResponseSuccess["data"];
      error: og.setSystemPropertyResponseError["data"];
    };
    delete: {
      path: { "name": string; "property": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.clearSystemPropertyResponseSuccess["data"];
      error: og.clearSystemPropertyResponseError["data"];
    };
  };
  "/systems/{name}/properties/{property}/samples": {
    get: {
      path: { "name": string; "property": string };
      query: NonNullable<Parameters<typeof og.listSystemPropertySeries>[2]>;
      body: never;
      bodyRequired: false;
      data: og.listSystemPropertySeriesResponseSuccess["data"];
      error: og.listSystemPropertySeriesResponseError["data"];
    };
  };
  "/systems/{name}/relationships": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemRelationshipsResponseSuccess["data"];
      error: og.listSystemRelationshipsResponseError["data"];
    };
  };
  "/systems/{name}/service-hours": {
    put: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setSystemServiceHours>[1]>;
      bodyRequired: true;
      data: og.setSystemServiceHoursResponseSuccess["data"];
      error: og.setSystemServiceHoursResponseError["data"];
    };
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSystemServiceHoursResponseSuccess["data"];
      error: og.deleteSystemServiceHoursResponseError["data"];
    };
  };
  "/systems/{name}/slots": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemSlotsResponseSuccess["data"];
      error: og.listSystemSlotsResponseError["data"];
    };
  };
  "/systems/{name}/slots/{slot}": {
    delete: {
      path: { "name": string; "slot": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteSystemSlotResponseSuccess["data"];
      error: og.deleteSystemSlotResponseError["data"];
    };
    patch: {
      path: { "name": string; "slot": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setSystemSlot>[2]>;
      bodyRequired: true;
      data: og.setSystemSlotResponseSuccess["data"];
      error: og.setSystemSlotResponseError["data"];
    };
  };
  "/systems/{name}/slots/{slot}/assignments/{component}": {
    put: {
      path: { "name": string; "slot": string; "component": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.assignSystemSlotResponseSuccess["data"];
      error: og.assignSystemSlotResponseError["data"];
    };
    delete: {
      path: { "name": string; "slot": string; "component": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.unassignSystemSlotResponseSuccess["data"];
      error: og.unassignSystemSlotResponseError["data"];
    };
  };
  "/systems/{name}/slots/{slot}/assignments/{component}:setRoute": {
    post: {
      path: { "name": string; "slot": string; "component": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setSystemSlotRoute>[3]>;
      bodyRequired: false;
      data: og.setSystemSlotRouteResponseSuccess["data"];
      error: og.setSystemSlotRouteResponseError["data"];
    };
  };
  "/systems/{name}/slots/{slot}/system-assignments/{child}": {
    put: {
      path: { "name": string; "slot": string; "child": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.assignSystemSlotChildResponseSuccess["data"];
      error: og.assignSystemSlotChildResponseError["data"];
    };
    delete: {
      path: { "name": string; "slot": string; "child": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.unassignSystemSlotChildResponseSuccess["data"];
      error: og.unassignSystemSlotChildResponseError["data"];
    };
  };
  "/systems/{name}/slots/{slot}:override": {
    post: {
      path: { "name": string; "slot": string };
      query: never;
      body: NonNullable<Parameters<typeof og.overrideSystemSlot>[2]>;
      bodyRequired: true;
      data: og.overrideSystemSlotResponseSuccess["data"];
      error: og.overrideSystemSlotResponseError["data"];
    };
  };
  "/systems/{name}/slots/{slot}:swapPositions": {
    post: {
      path: { "name": string; "slot": string };
      query: never;
      body: NonNullable<Parameters<typeof og.swapSlotPositions>[2]>;
      bodyRequired: true;
      data: og.swapSlotPositionsResponseSuccess["data"];
      error: og.swapSlotPositionsResponseError["data"];
    };
  };
  "/systems/{name}/system-calc-rules": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemSystemCalcRulesResponseSuccess["data"];
      error: og.listSystemSystemCalcRulesResponseError["data"];
    };
  };
  "/systems/{name}/system-event-rules": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemSystemEventRulesResponseSuccess["data"];
      error: og.listSystemSystemEventRulesResponseError["data"];
    };
  };
  "/systems/{name}:applyConnections": {
    post: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.applySystemConnectionsResponseSuccess["data"];
      error: og.applySystemConnectionsResponseError["data"];
    };
  };
  "/systems/{name}:listTags": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemTagsResponseSuccess["data"];
      error: og.listSystemTagsResponseError["data"];
    };
  };
  "/systems/{name}:move": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.moveSystem>[1]>;
      bodyRequired: true;
      data: og.moveSystemResponseSuccess["data"];
      error: og.moveSystemResponseError["data"];
    };
  };
  "/systems/{name}:removeTag": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.removeSystemTag>[1]>;
      bodyRequired: true;
      data: og.removeSystemTagResponseSuccess["data"];
      error: og.removeSystemTagResponseError["data"];
    };
  };
  "/systems/{name}:rename": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameSystem>[1]>;
      bodyRequired: true;
      data: og.renameSystemResponseSuccess["data"];
      error: og.renameSystemResponseError["data"];
    };
  };
  "/systems/{name}:resetName": {
    post: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.resetSystemNameResponseSuccess["data"];
      error: og.resetSystemNameResponseError["data"];
    };
  };
  "/systems/{name}:setTag": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setSystemTag>[1]>;
      bodyRequired: true;
      data: og.setSystemTagResponseSuccess["data"];
      error: og.setSystemTagResponseError["data"];
    };
  };
  "/systems:batchCreate": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.batchCreateSystems>[0]>;
      bodyRequired: true;
      data: og.batchCreateSystemsResponseSuccess["data"];
      error: og.batchCreateSystemsResponseError["data"];
    };
  };
  "/systems:checkName": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.checkSystemName>[0]>;
      bodyRequired: true;
      data: og.checkSystemNameResponseSuccess["data"];
      error: og.checkSystemNameResponseError["data"];
    };
  };
  "/systems:health": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listSystemHealthResponseSuccess["data"];
      error: og.listSystemHealthResponseError["data"];
    };
  };
  "/systems:previewLabels": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.previewSystemLabelsResponseSuccess["data"];
      error: og.previewSystemLabelsResponseError["data"];
    };
  };
  "/systems:recomputeLabels": {
    post: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.recomputeSystemLabelsResponseSuccess["data"];
      error: og.recomputeSystemLabelsResponseError["data"];
    };
  };
  "/systems:renderLabel": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.renderSystemLabel>[0]>;
      bodyRequired: true;
      data: og.renderSystemLabelResponseSuccess["data"];
      error: og.renderSystemLabelResponseError["data"];
    };
  };
  "/tags": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listTagsResponseSuccess["data"];
      error: og.listTagsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createTag>[0]>;
      bodyRequired: true;
      data: og.createTagResponseSuccess["data"];
      error: og.createTagResponseError["data"];
    };
  };
  "/tags/{name}": {
    delete: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteTagResponseSuccess["data"];
      error: og.deleteTagResponseError["data"];
    };
    patch: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateTag>[1]>;
      bodyRequired: true;
      data: og.updateTagResponseSuccess["data"];
      error: og.updateTagResponseError["data"];
    };
  };
  "/tags/{name}:clearPlatform": {
    post: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.clearPlatformTagResponseSuccess["data"];
      error: og.clearPlatformTagResponseError["data"];
    };
  };
  "/tags/{name}:setPlatform": {
    post: {
      path: { "name": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setPlatformTag>[1]>;
      bodyRequired: true;
      data: og.setPlatformTagResponseSuccess["data"];
      error: og.setPlatformTagResponseError["data"];
    };
  };
  "/tags/{name}:values": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listTagValuesResponseSuccess["data"];
      error: og.listTagValuesResponseError["data"];
    };
  };
  "/tasks": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listTasksResponseSuccess["data"];
      error: og.listTasksResponseError["data"];
    };
  };
  "/tasks/{id}": {
    get: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getTaskResponseSuccess["data"];
      error: og.getTaskResponseError["data"];
    };
  };
  "/telemetry:push": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.pushTelemetry>[0]>;
      bodyRequired: true;
      data: og.pushTelemetryResponseSuccess["data"];
      error: og.pushTelemetryResponseError["data"];
    };
  };
  "/templates": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listTemplates>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listTemplatesResponseSuccess["data"];
      error: og.listTemplatesResponseError["data"];
    };
  };
  "/templates/{template}": {
    get: {
      path: { "template": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getTemplateResponseSuccess["data"];
      error: og.getTemplateResponseError["data"];
    };
  };
  "/transports": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listTransportsResponseSuccess["data"];
      error: og.listTransportsResponseError["data"];
    };
  };
  "/unclaimed-sources": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listUnclaimedSourcesResponseSuccess["data"];
      error: og.listUnclaimedSourcesResponseError["data"];
    };
  };
  "/user-groups": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listGroupsResponseSuccess["data"];
      error: og.listGroupsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createGroup>[0]>;
      bodyRequired: true;
      data: og.createGroupResponseSuccess["data"];
      error: og.createGroupResponseError["data"];
    };
  };
  "/user-groups/{group}": {
    get: {
      path: { "group": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getGroupResponseSuccess["data"];
      error: og.getGroupResponseError["data"];
    };
    delete: {
      path: { "group": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteGroupResponseSuccess["data"];
      error: og.deleteGroupResponseError["data"];
    };
    patch: {
      path: { "group": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateGroup>[1]>;
      bodyRequired: true;
      data: og.updateGroupResponseSuccess["data"];
      error: og.updateGroupResponseError["data"];
    };
  };
  "/user-groups/{group}/grants": {
    get: {
      path: { "group": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listGroupGrantsResponseSuccess["data"];
      error: og.listGroupGrantsResponseError["data"];
    };
    post: {
      path: { "group": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createGroupGrant>[1]>;
      bodyRequired: true;
      data: og.createGroupGrantResponseSuccess["data"];
      error: og.createGroupGrantResponseError["data"];
    };
  };
  "/user-groups/{group}/grants/{grantId}": {
    delete: {
      path: { "group": string; "grantId": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.revokeGroupGrantResponseSuccess["data"];
      error: og.revokeGroupGrantResponseError["data"];
    };
  };
  "/user-groups/{group}/idp-mappings": {
    get: {
      path: { "group": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listGroupIdpMappingsResponseSuccess["data"];
      error: og.listGroupIdpMappingsResponseError["data"];
    };
    post: {
      path: { "group": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createGroupIdpMapping>[1]>;
      bodyRequired: true;
      data: og.createGroupIdpMappingResponseSuccess["data"];
      error: og.createGroupIdpMappingResponseError["data"];
    };
  };
  "/user-groups/{group}/idp-mappings/{mappingId}": {
    delete: {
      path: { "group": string; "mappingId": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteGroupIdpMappingResponseSuccess["data"];
      error: og.deleteGroupIdpMappingResponseError["data"];
    };
  };
  "/user-groups/{group}/members": {
    get: {
      path: { "group": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listGroupMembersResponseSuccess["data"];
      error: og.listGroupMembersResponseError["data"];
    };
    post: {
      path: { "group": string };
      query: never;
      body: NonNullable<Parameters<typeof og.addGroupMember>[1]>;
      bodyRequired: true;
      data: og.addGroupMemberResponseSuccess["data"];
      error: og.addGroupMemberResponseError["data"];
    };
  };
  "/user-groups/{group}/members/{user}": {
    delete: {
      path: { "group": string; "user": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.removeGroupMemberResponseSuccess["data"];
      error: og.removeGroupMemberResponseError["data"];
    };
  };
  "/user-groups/{group}:rename": {
    post: {
      path: { "group": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameGroup>[1]>;
      bodyRequired: true;
      data: og.renameGroupResponseSuccess["data"];
      error: og.renameGroupResponseError["data"];
    };
  };
  "/users": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.listUsers>[0]>;
      body: never;
      bodyRequired: false;
      data: og.listUsersResponseSuccess["data"];
      error: og.listUsersResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createUser>[0]>;
      bodyRequired: true;
      data: og.createUserResponseSuccess["data"];
      error: og.createUserResponseError["data"];
    };
  };
  "/users/{id}": {
    get: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getUserResponseSuccess["data"];
      error: og.getUserResponseError["data"];
    };
    delete: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteUserResponseSuccess["data"];
      error: og.deleteUserResponseError["data"];
    };
    patch: {
      path: { "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateUser>[1]>;
      bodyRequired: true;
      data: og.updateUserResponseSuccess["data"];
      error: og.updateUserResponseError["data"];
    };
  };
  "/users/{id}/avatar": {
    get: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getUserAvatarResponseSuccess["data"];
      error: og.getUserAvatarResponseError["data"];
    };
  };
  "/users/{id}/grants": {
    post: {
      path: { "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createGrant>[1]>;
      bodyRequired: true;
      data: og.createGrantResponseSuccess["data"];
      error: og.createGrantResponseError["data"];
    };
  };
  "/users/{id}/grants/{grantId}": {
    delete: {
      path: { "id": string; "grantId": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.revokeGrantResponseSuccess["data"];
      error: og.revokeGrantResponseError["data"];
    };
  };
  "/users/{id}/identity-links": {
    get: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listUserIdentityLinksResponseSuccess["data"];
      error: og.listUserIdentityLinksResponseError["data"];
    };
    post: {
      path: { "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.createUserIdentityLink>[1]>;
      bodyRequired: true;
      data: og.createUserIdentityLinkResponseSuccess["data"];
      error: og.createUserIdentityLinkResponseError["data"];
    };
  };
  "/users/{id}/identity-links/{link}": {
    delete: {
      path: { "id": string; "link": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteUserIdentityLinkResponseSuccess["data"];
      error: og.deleteUserIdentityLinkResponseError["data"];
    };
  };
  "/users/{id}/sessions": {
    get: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listUserSessionsResponseSuccess["data"];
      error: og.listUserSessionsResponseError["data"];
    };
  };
  "/users/{id}/sessions/{sid}:revoke": {
    post: {
      path: { "id": string; "sid": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.revokeUserSessionResponseSuccess["data"];
      error: og.revokeUserSessionResponseError["data"];
    };
  };
  "/users/{id}/sessions:revokeAll": {
    post: {
      path: { "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.revokeAllUserSessions>[1]>;
      bodyRequired: true;
      data: og.revokeAllUserSessionsResponseSuccess["data"];
      error: og.revokeAllUserSessionsResponseError["data"];
    };
  };
  "/users/{id}:archive": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.archiveUserResponseSuccess["data"];
      error: og.archiveUserResponseError["data"];
    };
  };
  "/users/{id}:disable": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.disableUserResponseSuccess["data"];
      error: og.disableUserResponseError["data"];
    };
  };
  "/users/{id}:enable": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.enableUserResponseSuccess["data"];
      error: og.enableUserResponseError["data"];
    };
  };
  "/users/{id}:impersonate": {
    post: {
      path: { "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.impersonateUser>[1]>;
      bodyRequired: true;
      data: og.impersonateUserResponseSuccess["data"];
      error: og.impersonateUserResponseError["data"];
    };
  };
  "/users/{id}:purge": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.purgeUserResponseSuccess["data"];
      error: og.purgeUserResponseError["data"];
    };
  };
  "/users/{id}:removeAvatar": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.removeUserAvatarResponseSuccess["data"];
      error: og.removeUserAvatarResponseError["data"];
    };
  };
  "/users/{id}:resetPassword": {
    post: {
      path: { "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.resetUserPassword>[1]>;
      bodyRequired: true;
      data: og.resetUserPasswordResponseSuccess["data"];
      error: og.resetUserPasswordResponseError["data"];
    };
  };
  "/users/{id}:restore": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.restoreUserResponseSuccess["data"];
      error: og.restoreUserResponseError["data"];
    };
  };
  "/users/{id}:setAvatar": {
    post: {
      path: { "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.setUserAvatar>[1]>;
      bodyRequired: true;
      data: og.setUserAvatarResponseSuccess["data"];
      error: og.setUserAvatarResponseError["data"];
    };
  };
  "/users/{id}:undelete": {
    post: {
      path: { "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.undeleteUserResponseSuccess["data"];
      error: og.undeleteUserResponseError["data"];
    };
  };
  "/variables": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listVariablesResponseSuccess["data"];
      error: og.listVariablesResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createVariable>[0]>;
      bodyRequired: true;
      data: og.createVariableResponseSuccess["data"];
      error: og.createVariableResponseError["data"];
    };
  };
  "/variables/{variable}": {
    delete: {
      path: { "variable": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteVariableResponseSuccess["data"];
      error: og.deleteVariableResponseError["data"];
    };
    patch: {
      path: { "variable": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateVariable>[1]>;
      bodyRequired: true;
      data: og.updateVariableResponseSuccess["data"];
      error: og.updateVariableResponseError["data"];
    };
  };
  "/vendors": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.listVendorsResponseSuccess["data"];
      error: og.listVendorsResponseError["data"];
    };
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.createVendor>[0]>;
      bodyRequired: true;
      data: og.createVendorResponseSuccess["data"];
      error: og.createVendorResponseError["data"];
    };
  };
  "/vendors/{namespace}/{id}": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getVendorResponseSuccess["data"];
      error: og.getVendorResponseError["data"];
    };
    delete: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.deleteVendorResponseSuccess["data"];
      error: og.deleteVendorResponseError["data"];
    };
    patch: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.updateVendor>[2]>;
      bodyRequired: true;
      data: og.updateVendorResponseSuccess["data"];
      error: og.updateVendorResponseError["data"];
    };
  };
  "/vendors/{namespace}/{id}:rename": {
    post: {
      path: { "namespace": string; "id": string };
      query: never;
      body: NonNullable<Parameters<typeof og.renameVendor>[2]>;
      bodyRequired: true;
      data: og.renameVendorResponseSuccess["data"];
      error: og.renameVendorResponseError["data"];
    };
  };
  "/views/calc-rules/{namespace}/{name}/bind-options": {
    get: {
      path: { "namespace": string; "name": string };
      query: NonNullable<Parameters<typeof og.getCalcRuleBindOptionsView>[2]>;
      body: never;
      bodyRequired: false;
      data: og.getCalcRuleBindOptionsViewResponseSuccess["data"];
      error: og.getCalcRuleBindOptionsViewResponseError["data"];
    };
  };
  "/views/calc-rules/{namespace}/{name}/bindings": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getCalcRuleBindingsViewResponseSuccess["data"];
      error: og.getCalcRuleBindingsViewResponseError["data"];
    };
  };
  "/views/components/{name}/calc-rules": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentCalcRulesViewResponseSuccess["data"];
      error: og.getComponentCalcRulesViewResponseError["data"];
    };
  };
  "/views/components/{name}/event-rules": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentEventRulesViewResponseSuccess["data"];
      error: og.getComponentEventRulesViewResponseError["data"];
    };
  };
  "/views/components/{name}/glance": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getComponentGlanceViewResponseSuccess["data"];
      error: og.getComponentGlanceViewResponseError["data"];
    };
  };
  "/views/event-rules/{namespace}/{name}/bind-options": {
    get: {
      path: { "namespace": string; "name": string };
      query: NonNullable<Parameters<typeof og.getEventRuleBindOptionsView>[2]>;
      body: never;
      bodyRequired: false;
      data: og.getEventRuleBindOptionsViewResponseSuccess["data"];
      error: og.getEventRuleBindOptionsViewResponseError["data"];
    };
  };
  "/views/event-rules/{namespace}/{name}/bindings": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getEventRuleBindingsViewResponseSuccess["data"];
      error: og.getEventRuleBindingsViewResponseError["data"];
    };
  };
  "/views/fleet": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getFleetViewResponseSuccess["data"];
      error: og.getFleetViewResponseError["data"];
    };
  };
  "/views/platform": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getPlatformViewResponseSuccess["data"];
      error: og.getPlatformViewResponseError["data"];
    };
  };
  "/views/platform/simulation": {
    get: {
      path: never;
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getPlatformSimulationViewResponseSuccess["data"];
      error: og.getPlatformSimulationViewResponseError["data"];
    };
  };
  "/views/products/{namespace}/{id}/calc-rules": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getProductCalcRulesViewResponseSuccess["data"];
      error: og.getProductCalcRulesViewResponseError["data"];
    };
  };
  "/views/products/{namespace}/{id}/event-rules": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getProductEventRulesViewResponseSuccess["data"];
      error: og.getProductEventRulesViewResponseError["data"];
    };
  };
  "/views/standards/{namespace}/{id}/system-calc-rules": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getStandardSystemCalcRulesViewResponseSuccess["data"];
      error: og.getStandardSystemCalcRulesViewResponseError["data"];
    };
  };
  "/views/standards/{namespace}/{id}/system-event-rules": {
    get: {
      path: { "namespace": string; "id": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getStandardSystemEventRulesViewResponseSuccess["data"];
      error: og.getStandardSystemEventRulesViewResponseError["data"];
    };
  };
  "/views/system-calc-rules/{namespace}/{name}/bind-options": {
    get: {
      path: { "namespace": string; "name": string };
      query: NonNullable<Parameters<typeof og.getSystemCalcRuleBindOptionsView>[2]>;
      body: never;
      bodyRequired: false;
      data: og.getSystemCalcRuleBindOptionsViewResponseSuccess["data"];
      error: og.getSystemCalcRuleBindOptionsViewResponseError["data"];
    };
  };
  "/views/system-calc-rules/{namespace}/{name}/bindings": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSystemCalcRuleBindingsViewResponseSuccess["data"];
      error: og.getSystemCalcRuleBindingsViewResponseError["data"];
    };
  };
  "/views/system-event-rules/{namespace}/{name}/bind-options": {
    get: {
      path: { "namespace": string; "name": string };
      query: NonNullable<Parameters<typeof og.getSystemEventRuleBindOptionsView>[2]>;
      body: never;
      bodyRequired: false;
      data: og.getSystemEventRuleBindOptionsViewResponseSuccess["data"];
      error: og.getSystemEventRuleBindOptionsViewResponseError["data"];
    };
  };
  "/views/system-event-rules/{namespace}/{name}/bindings": {
    get: {
      path: { "namespace": string; "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSystemEventRuleBindingsViewResponseSuccess["data"];
      error: og.getSystemEventRuleBindingsViewResponseError["data"];
    };
  };
  "/views/systems/{name}/glance": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSystemGlanceViewResponseSuccess["data"];
      error: og.getSystemGlanceViewResponseError["data"];
    };
  };
  "/views/systems/{name}/system-calc-rules": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSystemSystemCalcRulesViewResponseSuccess["data"];
      error: og.getSystemSystemCalcRulesViewResponseError["data"];
    };
  };
  "/views/systems/{name}/system-event-rules": {
    get: {
      path: { "name": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.getSystemSystemEventRulesViewResponseSuccess["data"];
      error: og.getSystemSystemEventRulesViewResponseError["data"];
    };
  };
  "/views/windowed-value": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.getWindowedValueView>[0]>;
      body: never;
      bodyRequired: false;
      data: og.getWindowedValueViewResponseSuccess["data"];
      error: og.getWindowedValueViewResponseError["data"];
    };
  };
  "/views:run": {
    post: {
      path: never;
      query: never;
      body: NonNullable<Parameters<typeof og.runViews>[0]>;
      bodyRequired: true;
      data: og.runViewsResponseSuccess["data"];
      error: og.runViewsResponseError["data"];
    };
  };
  "/views:watch": {
    get: {
      path: never;
      query: NonNullable<Parameters<typeof og.watchViews>[0]>;
      body: never;
      bodyRequired: false;
      data: og.watchViewsResponseSuccess["stream"];
      error: og.watchViewsResponseError["data"];
    };
  };
  "/webhooks/{token}": {
    get: {
      path: { "token": string };
      query: never;
      body: never;
      bodyRequired: false;
      data: og.verifyWebhookResponseSuccess["data"];
      error: og.verifyWebhookResponseError["data"];
    };
    post: {
      path: { "token": string };
      query: never;
      body: NonNullable<Parameters<typeof og.receiveWebhook>[1]>;
      bodyRequired: true;
      data: og.receiveWebhookResponseSuccess["data"];
      error: og.receiveWebhookResponseError["data"];
    };
  };
}
