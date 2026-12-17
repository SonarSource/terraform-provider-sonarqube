# Products of each resource and data source

The products that each resource and data source supports, and why. The rules
are in the "SonarQube Cloud and SonarQube Server" section of `AGENTS.md`.
Add a row before you add a resource or data source, and update a row when a
decision changes.

The provider supports SonarQube Cloud only. "Shared" means that the resource
will also work on SonarQube Server when the provider supports it.

## Resources

| Resource | Products | Reason |
| --- | --- | --- |
| `sonarqube_group` | Shared | Name and description have the same meaning on both products. Only Cloud requires an organization. Both products rename a group in place and delete it. Cloud imports `<organization>/<name>`; Server imports `<name>`. Both Web API v2 group APIs use a UUID as the group id. |
| `sonarqube_group_member` | Shared | A group name and a login identify the membership on both products, and destroy removes the user from the group on both. Only Cloud requires an organization. Cloud imports `<organization>/<group_name>/<login>`; Server will import `<group_name>/<login>`. Only the API differs: Cloud uses `api/user_groups/*`, and Server uses the Web API v2 group memberships, because it deprecates `api/user_groups/add_user` since 10.4. |
| `sonarqube_quality_profile` | Shared | The name, the language and the parent have the same meaning on both products, and both rename a profile in place, change its parent in place and delete it with its descendants. Only Cloud requires an organization. Cloud imports `<organization>/<language>/<name>`; Server will import `<language>/<name>`. Both use the same `api/qualityprofiles/*` web services. The server checks the language keys. |
| `sonarqube_quality_profile_rule` | Shared | The profile key identifies a profile on both products, and the rule key, the parameters and the impacts have the same meaning. Both products use the same `api/qualityprofiles/activate_rule` and `deactivate_rule` web services and `api/rules/search`. The resource has no scope attribute, because the profile key is enough, and the import ID `<quality_profile_key>/<rule>` is the same on both products. The `impacts` of `activate_rule` work differently on SonarQube Server (see `APIS.md`), so the reset before a removed key and the check of the applied impacts need a review for SonarQube Server. This does not change the meaning of the configuration. `active = false` uses `deactivate_rule` on both products. SonarQube Server has the same setting `sonar.qualityProfiles.allowDisableInheritedRules`, and an administrator can turn it off. |
| `sonarqube_project_quality_profile` | Shared | Both products identify the profile by its key and the project by its key, and both use the same `api/qualityprofiles/add_project`, `remove_project` and `search` web services. Create and update assign the profile, and destroy makes the project use the default profile again, on both products. Only the scope is different: Cloud requires an organization and imports `<organization>/<project_key>/<language>`; Server will import `<project_key>/<language>`. |
| `sonarqube_quality_profile_editor` | Shared | Both products let a group or a user edit one custom profile, with the same `api/qualityprofiles/add_group`, `add_user`, `remove_group`, `remove_user`, `search_groups` and `search_users` web services. The profile key, the group name and the login have the same meaning, and destroy takes the right on both products. Only the scope is different: Cloud requires an organization and imports `<organization>/<quality_profile_key>/group/<name>` or `.../user/<login>`; Server will import without the organization. |
| `sonarqube_project` | Shared | Only the scope is different. SonarQube Server has no organizations, so the provider will refuse `organization` and the import ID will be `key` there. The schema will then make `organization` optional, and the provider will require it on SonarQube Cloud. Both products create and delete a project with the same web service, and rename its main branch in place with the same `api/project_branches/rename`. |
| `sonarqube_cloud_organization` | SonarQube Cloud | SonarQube Server has no organizations. |
| `sonarqube_cloud_organization_permissions` | SonarQube Cloud | The grants belong to an organization. SonarQube Server has no organizations, so the required scope and import ID differ. |
| `sonarqube_cloud_project_permissions` | SonarQube Cloud | The resource requires `organization`, and the import ID is `<organization>/<project_key>/...`. SonarQube Server has no organizations. The public-project rule reads the visibility through the Cloud Web API v2 project API. |
| `sonarqube_cloud_organization_quality_gate_settings` | SonarQube Cloud | SonarQube Server has no organization setting to ignore duplication and coverage conditions on small changes. |
| `sonarqube_cloud_organization_automatic_analysis` | SonarQube Cloud | The value belongs to an organization, and SonarQube Server has no organizations and no Automatic Analysis. |
| `sonarqube_cloud_organization_remediation_agent` | SonarQube Cloud | The settings belong to an organization, and SonarQube Server has no organizations and no SonarQube Remediation Agent. |
| `sonarqube_cloud_organization_binding` | SonarQube Cloud | SonarQube Server has no organizations. It connects to a DevOps platform through integration settings of the instance, which have a different schema. |
| `sonarqube_cloud_organization_gitlab_self_managed_binding` | SonarQube Cloud | SonarQube Server has no organizations. It connects to GitLab through integration settings of the instance. The resource is separate from `sonarqube_cloud_organization_binding`, because its required attributes are different (an instance address, a group and a token, not a GitHub installation), and it also manages the GitLab configuration of the organization. |
| `sonarqube_cloud_project_binding` | SonarQube Cloud | A SonarQube Server binding needs the key of a DevOps platform integration and attributes for each platform. It also has a real delete, but on SonarQube Cloud a destroy only removes the binding from the state. |
| `sonarqube_cloud_quality_gate` | SonarQube Cloud | Cloud gates use organization scope, UUIDs, an AI Code Assurance flag, and condition metric identifiers that Server does not share. The required schema and import ID therefore differ. |
| `sonarqube_cloud_organization_default_quality_gate` | SonarQube Cloud | The default belongs to an organization, which SonarQube Server does not have. On SonarQube Server, the default belongs to the instance, and the import ID is different. |
| `sonarqube_cloud_organization_default_quality_profile` | SonarQube Cloud | The default belongs to an organization, which SonarQube Server does not have. On SonarQube Server, the default of each language belongs to the instance, and the import ID is different. |
| `sonarqube_cloud_project_quality_gate` | SonarQube Cloud | The assignment uses organization scope and gate UUIDs, and the import ID is `<organization>/<project_key>`. SonarQube Server has no organizations and names a gate by its name. |
| `sonarqube_cloud_project_automatic_analysis` | SonarQube Cloud | SonarQube Server has no Automatic Analysis. A project on SonarQube Server gets its analyses from a scanner only. |
| `sonarqube_cloud_scoped_organization_token` | SonarQube Cloud | The token belongs to an organization. SonarQube Server tokens belong to users and have a different lifecycle. |
| `sonarqube_cloud_enterprise` | SonarQube Cloud | A SonarQube Cloud enterprise groups organizations under one license. SonarQube Server has no organizations and no enterprise entity. |
| `sonarqube_cloud_enterprise_organization` | SonarQube Cloud | It attaches an organization to an enterprise. SonarQube Server has no organizations and no enterprise entity. |
| `sonarqube_cloud_portfolio` | SonarQube Cloud | A SonarQube Cloud portfolio belongs to an enterprise, has a UUID and selects projects by organization too. A SonarQube Server portfolio has a key that the user sets, which is a required attribute and the import ID, and its selection modes are different. |
| `sonarqube_cloud_portfolio_permissions` | SonarQube Cloud | It gives the `admin`, `edit` and `view` roles of a SonarQube Cloud portfolio, through the Cloud Web API v2, to a group by UUID or to a user by login. SonarQube Server portfolios use the permissions of the Server permission API. |

## Data sources

| Data source | Products | Reason |
| --- | --- | --- |
| `sonarqube_group` | Shared | The same name and description identify a group on both products. Only Cloud requires an organization. The client handles each product's group ID and API. |
| `sonarqube_quality_profile` | Shared | The same name and language identify a profile on both products, also a built-in profile. Only Cloud requires an organization. |
| `sonarqube_cloud_organization` | SonarQube Cloud | SonarQube Server has no organizations. |
| `sonarqube_cloud_organization_binding` | SonarQube Cloud | Same reason as the resource. |
| `sonarqube_cloud_project_binding` | SonarQube Cloud | Same reason as the resource. |
| `sonarqube_cloud_dop_applications` | SonarQube Cloud | It lists the DevOps platform applications of a SonarQube Cloud instance, which an organization binding uses. SonarQube Server keeps DevOps platform integration settings instead, with a different schema. |
| `sonarqube_cloud_quality_gate` | SonarQube Cloud | Same Cloud-specific gate identity and attributes as the resource. |
| `sonarqube_cloud_enterprise` | SonarQube Cloud | Same reason as the resource. |
| `sonarqube_cloud_portfolio` | SonarQube Cloud | Same reason as the resource. |
