// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package workspace

import "strings"

const scopePrefix = "https://www.googleapis.com/auth/"

// OAuth scopes used by the provider.
const (
	ScopeCustomerReadonly            = scopePrefix + "admin.directory.customer.readonly"
	ScopeCustomer                    = scopePrefix + "admin.directory.customer"
	ScopeDomain                      = scopePrefix + "admin.directory.domain"
	ScopeDomainReadonly              = scopePrefix + "admin.directory.domain.readonly"
	ScopeOrgUnit                     = scopePrefix + "admin.directory.orgunit"
	ScopeOrgUnitReadonly             = scopePrefix + "admin.directory.orgunit.readonly"
	ScopeUserSchema                  = scopePrefix + "admin.directory.userschema"
	ScopeUserSchemaReadonly          = scopePrefix + "admin.directory.userschema.readonly"
	ScopeGroup                       = scopePrefix + "admin.directory.group"
	ScopeGroupReadonly               = scopePrefix + "admin.directory.group.readonly"
	ScopeGroupMember                 = scopePrefix + "admin.directory.group.member"
	ScopeGroupMemberReadonly         = scopePrefix + "admin.directory.group.member.readonly"
	ScopeUser                        = scopePrefix + "admin.directory.user"
	ScopeUserReadonly                = scopePrefix + "admin.directory.user.readonly"
	ScopeRoleManagement              = scopePrefix + "admin.directory.rolemanagement"
	ScopeRoleManagementReadonly      = scopePrefix + "admin.directory.rolemanagement.readonly"
	ScopeGroupsSettings              = scopePrefix + "apps.groups.settings"
	ScopeCloudIdentityGroups         = scopePrefix + "cloud-identity.groups"
	ScopeCloudIdentityGroupsReadonly = scopePrefix + "cloud-identity.groups.readonly"
	ScopeCloudPlatform               = scopePrefix + "cloud-platform"
	ScopeChromePolicy                = scopePrefix + "chrome.management.policy"
	ScopeChromePolicyReadonly        = scopePrefix + "chrome.management.policy.readonly"
)

// DefaultScopes are requested for tokens the provider mints. They cover the
// resources and never grow within a major version.
var DefaultScopes = []string{
	ScopeOrgUnit,
	ScopeDomain,
	ScopeUserSchema,
	ScopeGroup,
	ScopeGroupsSettings,
}

// API identifies a Google API the provider calls.
type API int

const (
	APIDirectory API = iota
	APIGroupsSettings
	APICloudIdentity
	APIChromePolicy
)

// Title is the API's display name in the Google Cloud console.
func (a API) Title() string {
	switch a {
	case APIGroupsSettings:
		return "Groups Settings API"
	case APICloudIdentity:
		return "Cloud Identity API"
	case APIChromePolicy:
		return "Chrome Policy API"
	default:
		return "Admin SDK API"
	}
}

// Service is the API's service name, used to enable it in a project.
func (a API) Service() string {
	switch a {
	case APIGroupsSettings:
		return "groupssettings.googleapis.com"
	case APICloudIdentity:
		return "cloudidentity.googleapis.com"
	case APIChromePolicy:
		return "chromepolicy.googleapis.com"
	default:
		return "admin.googleapis.com"
	}
}

// Op describes one API method the provider calls: the scopes Google accepts
// for it and the Admin console privilege it needs.
type Op struct {
	Method    string
	API       API
	Action    string
	Scopes    []string
	Privilege string
}

// ShortScopes returns the accepted scopes without the common URL prefix.
func (o Op) ShortScopes() []string {
	out := make([]string, len(o.Scopes))
	for i, s := range o.Scopes {
		out[i] = ShortScope(s)
	}
	return out
}

// ShortScope strips the https://www.googleapis.com/auth/ prefix.
func ShortScope(s string) string {
	return strings.TrimPrefix(s, scopePrefix)
}

const (
	privOrgUnitsRead   = "Organizational Units: Read"
	privOrgUnitsWrite  = "Organizational Units: Create, Update and Delete"
	privDomains        = "Domain Settings"
	privSchemas        = "Users: Manage user custom attributes"
	privGroupsRead     = "Groups: Read"
	privGroupsWrite    = "Groups: Create, Update and Delete"
	privSecurityLabel  = "Super Admin or Groups Admin (required to add the security label)"
	privRolesRead      = "Admin roles: Read"
	privCustomerRead   = "any admin role"
	privGroupsSettings = "Groups: Read and Update"
	privRolesWrite     = "Admin roles: Create, Update and Delete (most changes need a Super Admin)"
	privUsersRead      = "Users: Read"
	privChromeRead     = "Chrome Management: Settings (read)"
	privChromeWrite    = "Chrome Management: Settings (manage user and device settings)"
)

// Operations, with scopes taken from Google's discovery documents.
var (
	OpCustomerGet = Op{"customers.get", APIDirectory, "read the customer", []string{ScopeCustomerReadonly, ScopeCustomer}, privCustomerRead}

	OpOrgUnitGet    = Op{"orgunits.get", APIDirectory, "read an organizational unit", []string{ScopeOrgUnitReadonly, ScopeOrgUnit}, privOrgUnitsRead}
	OpOrgUnitList   = Op{"orgunits.list", APIDirectory, "list organizational units", []string{ScopeOrgUnitReadonly, ScopeOrgUnit}, privOrgUnitsRead}
	OpOrgUnitInsert = Op{"orgunits.insert", APIDirectory, "create an organizational unit", []string{ScopeOrgUnit}, privOrgUnitsWrite}
	OpOrgUnitPatch  = Op{"orgunits.patch", APIDirectory, "update an organizational unit", []string{ScopeOrgUnit}, privOrgUnitsWrite}
	OpOrgUnitDelete = Op{"orgunits.delete", APIDirectory, "delete an organizational unit", []string{ScopeOrgUnit}, privOrgUnitsWrite}

	OpDomainGet    = Op{"domains.get", APIDirectory, "read a domain", []string{ScopeDomainReadonly, ScopeDomain}, privDomains}
	OpDomainInsert = Op{"domains.insert", APIDirectory, "add a domain", []string{ScopeDomain}, privDomains}
	OpDomainDelete = Op{"domains.delete", APIDirectory, "remove a domain", []string{ScopeDomain}, privDomains}

	OpDomainAliasGet    = Op{"domainAliases.get", APIDirectory, "read a domain alias", []string{ScopeDomainReadonly, ScopeDomain}, privDomains}
	OpDomainAliasInsert = Op{"domainAliases.insert", APIDirectory, "add a domain alias", []string{ScopeDomain}, privDomains}
	OpDomainAliasDelete = Op{"domainAliases.delete", APIDirectory, "remove a domain alias", []string{ScopeDomain}, privDomains}

	OpSchemaGet    = Op{"schemas.get", APIDirectory, "read a custom schema", []string{ScopeUserSchemaReadonly, ScopeUserSchema}, privSchemas}
	OpSchemaInsert = Op{"schemas.insert", APIDirectory, "create a custom schema", []string{ScopeUserSchema}, privSchemas}
	OpSchemaPatch  = Op{"schemas.patch", APIDirectory, "update a custom schema", []string{ScopeUserSchema}, privSchemas}
	OpSchemaDelete = Op{"schemas.delete", APIDirectory, "delete a custom schema", []string{ScopeUserSchema}, privSchemas}

	OpGroupGet         = Op{"groups.get", APIDirectory, "read a group", []string{ScopeGroupReadonly, ScopeGroup}, privGroupsRead}
	OpGroupList        = Op{"groups.list", APIDirectory, "list groups", []string{ScopeGroupReadonly, ScopeGroup}, privGroupsRead}
	OpGroupInsert      = Op{"groups.insert", APIDirectory, "create a group", []string{ScopeGroup}, privGroupsWrite}
	OpGroupPatch       = Op{"groups.patch", APIDirectory, "update a group", []string{ScopeGroup}, privGroupsWrite}
	OpGroupDelete      = Op{"groups.delete", APIDirectory, "delete a group", []string{ScopeGroup}, privGroupsWrite}
	OpGroupAliasInsert = Op{"groups.aliases.insert", APIDirectory, "add a group alias", []string{ScopeGroup}, privGroupsWrite}
	OpGroupAliasDelete = Op{"groups.aliases.delete", APIDirectory, "remove a group alias", []string{ScopeGroup}, privGroupsWrite}

	OpGroupSettingsGet   = Op{"groupsSettings.groups.get", APIGroupsSettings, "read group settings", []string{ScopeGroupsSettings}, privGroupsSettings}
	OpGroupSettingsPatch = Op{"groupsSettings.groups.patch", APIGroupsSettings, "update group settings", []string{ScopeGroupsSettings}, privGroupsSettings}

	OpCIGroupLookup = Op{"cloudidentity.groups.lookup", APICloudIdentity, "look up a group's security label", []string{ScopeCloudIdentityGroupsReadonly, ScopeCloudIdentityGroups, ScopeCloudPlatform}, privGroupsRead}
	OpCIGroupGet    = Op{"cloudidentity.groups.get", APICloudIdentity, "read a group's security label", []string{ScopeCloudIdentityGroupsReadonly, ScopeCloudIdentityGroups, ScopeCloudPlatform}, privGroupsRead}
	OpCIGroupPatch  = Op{"cloudidentity.groups.patch", APICloudIdentity, "add a group's security label", []string{ScopeCloudIdentityGroups, ScopeCloudPlatform}, privSecurityLabel}

	OpRoleGet              = Op{"roles.get", APIDirectory, "read an admin role", []string{ScopeRoleManagementReadonly, ScopeRoleManagement}, privRolesRead}
	OpRoleInsert           = Op{"roles.insert", APIDirectory, "create an admin role", []string{ScopeRoleManagement}, privRolesWrite}
	OpRolePatch            = Op{"roles.patch", APIDirectory, "update an admin role", []string{ScopeRoleManagement}, privRolesWrite}
	OpRoleDelete           = Op{"roles.delete", APIDirectory, "delete an admin role", []string{ScopeRoleManagement}, privRolesWrite}
	OpRoleAssignmentGet    = Op{"roleAssignments.get", APIDirectory, "read an admin role assignment", []string{ScopeRoleManagementReadonly, ScopeRoleManagement}, privRolesRead}
	OpRoleAssignmentInsert = Op{"roleAssignments.insert", APIDirectory, "assign an admin role", []string{ScopeRoleManagement}, privRolesWrite}
	OpRoleAssignmentDelete = Op{"roleAssignments.delete", APIDirectory, "remove an admin role assignment", []string{ScopeRoleManagement}, privRolesWrite}

	OpMemberGet    = Op{"members.get", APIDirectory, "read a group member", []string{ScopeGroupMemberReadonly, ScopeGroupMember, ScopeGroupReadonly, ScopeGroup}, privGroupsRead}
	OpMemberList   = Op{"members.list", APIDirectory, "list group members", []string{ScopeGroupMemberReadonly, ScopeGroupMember, ScopeGroupReadonly, ScopeGroup}, privGroupsRead}
	OpMemberInsert = Op{"members.insert", APIDirectory, "add a group member", []string{ScopeGroupMember, ScopeGroup}, privGroupsWrite}
	OpMemberPatch  = Op{"members.patch", APIDirectory, "update a group member", []string{ScopeGroupMember, ScopeGroup}, privGroupsWrite}
	OpMemberDelete = Op{"members.delete", APIDirectory, "remove a group member", []string{ScopeGroupMember, ScopeGroup}, privGroupsWrite}

	OpChromeSchemaGet      = Op{"chromepolicy.policySchemas.get", APIChromePolicy, "read a Chrome policy schema", []string{ScopeChromePolicyReadonly, ScopeChromePolicy}, privChromeRead}
	OpChromeResolve        = Op{"chromepolicy.policies.resolve", APIChromePolicy, "read Chrome policies", []string{ScopeChromePolicyReadonly, ScopeChromePolicy}, privChromeRead}
	OpChromeOUModify       = Op{"chromepolicy.policies.orgunits.batchModify", APIChromePolicy, "set Chrome policies on an org unit", []string{ScopeChromePolicy}, privChromeWrite}
	OpChromeOUInherit      = Op{"chromepolicy.policies.orgunits.batchInherit", APIChromePolicy, "reset Chrome policies on an org unit", []string{ScopeChromePolicy}, privChromeWrite}
	OpChromeGroupModify    = Op{"chromepolicy.policies.groups.batchModify", APIChromePolicy, "set Chrome policies on a group", []string{ScopeChromePolicy}, privChromeWrite}
	OpChromeGroupDelete    = Op{"chromepolicy.policies.groups.batchDelete", APIChromePolicy, "remove Chrome policies from a group", []string{ScopeChromePolicy}, privChromeWrite}
	OpChromeListPriority   = Op{"chromepolicy.policies.groups.listGroupPriorityOrdering", APIChromePolicy, "read a Chrome group priority ordering", []string{ScopeChromePolicyReadonly, ScopeChromePolicy}, privChromeRead}
	OpChromeUpdatePriority = Op{"chromepolicy.policies.groups.updateGroupPriorityOrdering", APIChromePolicy, "set a Chrome group priority ordering", []string{ScopeChromePolicy}, privChromeWrite}
	OpChromeUploadFile     = Op{"chromepolicy.media.upload", APIChromePolicy, "upload a Chrome policy file", []string{ScopeChromePolicy}, privChromeWrite}

	OpUserGet = Op{"users.get", APIDirectory, "look up a user", []string{ScopeUserReadonly, ScopeUser}, privUsersRead}

	OpPrivilegeList      = Op{"privileges.list", APIDirectory, "list admin privileges", []string{ScopeRoleManagementReadonly, ScopeRoleManagement}, privRolesRead}
	OpRoleList           = Op{"roles.list", APIDirectory, "list admin roles", []string{ScopeRoleManagementReadonly, ScopeRoleManagement}, privRolesRead}
	OpRoleAssignmentList = Op{"roleAssignments.list", APIDirectory, "list admin role assignments", []string{ScopeRoleManagementReadonly, ScopeRoleManagement}, privRolesRead}
)

// AllOps lists every operation, for coverage tests.
func AllOps() []Op {
	return []Op{
		OpCustomerGet,
		OpOrgUnitGet, OpOrgUnitList, OpOrgUnitInsert, OpOrgUnitPatch, OpOrgUnitDelete,
		OpDomainGet, OpDomainInsert, OpDomainDelete,
		OpDomainAliasGet, OpDomainAliasInsert, OpDomainAliasDelete,
		OpSchemaGet, OpSchemaInsert, OpSchemaPatch, OpSchemaDelete,
		OpGroupGet, OpGroupList, OpGroupInsert, OpGroupPatch, OpGroupDelete, OpGroupAliasInsert, OpGroupAliasDelete,
		OpGroupSettingsGet, OpGroupSettingsPatch,
		OpCIGroupLookup, OpCIGroupGet, OpCIGroupPatch,
		OpPrivilegeList, OpRoleList, OpRoleAssignmentList,
		OpRoleGet, OpRoleInsert, OpRolePatch, OpRoleDelete,
		OpRoleAssignmentGet, OpRoleAssignmentInsert, OpRoleAssignmentDelete,
		OpMemberGet, OpMemberList, OpMemberInsert, OpMemberPatch, OpMemberDelete,
		OpUserGet,
		OpChromeSchemaGet, OpChromeResolve, OpChromeOUModify, OpChromeOUInherit, OpChromeGroupModify, OpChromeGroupDelete,
		OpChromeListPriority, OpChromeUpdatePriority, OpChromeUploadFile,
	}
}
