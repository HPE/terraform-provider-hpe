// (C) Copyright 2025-2026 Hewlett Packard Enterprise Development LP

package morpheus

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/appliancesetup"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/backuphost"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/backupinstance"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/backupjob"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/budget"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/certificate"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/cloud"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/cloudaffinitygroup"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/cloudaffinitygroupmember"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/cluster"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/clusteraffinitygroup"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/clusteraffinitygroupmember"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/clusternamespace"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/containerscript"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/cyphersecret"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/datastore"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/deployment"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/group"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/host"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/hostpowerstate"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/hostprofile"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/image"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/instance"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/instanceclone"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/instancenode"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/instancepowerstate"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/instancesnapshot"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/license"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/loadbalancer"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/loadbalancermonitor"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/loadbalancerpool"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/loadbalancerprofile"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/loadbalancervirtualserver"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/monitoringalert"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/monitoringcheck"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/monitoringgroup"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/network"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkdhcpserver"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkdomain"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkfirewallrule"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkfirewallrulegroup"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkfloatingip"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkgroup"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkpool"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkpoolip"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkpoolserver"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkrouter"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkrouterbgpneighbor"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkrouterfirewallrule"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkrouterfirewallrulegroup"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkrouternat"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkrouterroute"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/networkserver"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/optionlist"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/ostype"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/ostypeimage"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/plugin"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/policy"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/powerschedule"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/provisioninglicense"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/role"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/securitygroup"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/securitygrouprule"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/serviceplan"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/settingappliance"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/settingbackup"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/settingwhitelabel"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/storagebucket"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/storageserver"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/storagevolume"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/subnet"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/task"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/taskpowershellscript"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/taskshellscript"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/tenant"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/user"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/vdiapp"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/vdigateway"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/vdipool"
	"github.com/HPE/terraform-provider-hpe/morpheus/framework/resources/virtualswitch"
)

func (p *MorpheusProvider) Resources(
	_ context.Context,
) []func() resource.Resource {
	resources := []func() resource.Resource{
		// Existing resources
		appliancesetup.NewResource,
		cloud.NewResource,
		datastore.NewResource,
		group.NewResource,
		hostprofile.NewResource,
		host.NewResource,
		hostpowerstate.NewResource,
		image.NewResource,
		loadbalancer.NewResource,
		loadbalancermonitor.NewResource,
		loadbalancerpool.NewResource,
		loadbalancerprofile.NewResource,
		loadbalancervirtualserver.NewResource,
		network.NewResource,
		networkdomain.NewResource,
		networkfirewallrule.NewResource,
		networkfirewallrulegroup.NewResource,
		networkdhcpserver.NewResource,
		networkrouter.NewResource,
		networkrouterbgpneighbor.NewResource,
		networkrouterroute.NewResource,
		ostype.NewResource,
		ostypeimage.NewResource,
		user.NewResource,
		role.NewResource,
		serviceplan.NewResource,
		task.NewResource,
		taskshellscript.NewResource,
		taskpowershellscript.NewResource,
		instance.NewResource,
		instancepowerstate.NewResource,
		instancenode.NewResource,
		instanceclone.NewResource,
		instancesnapshot.NewResource,
		policy.NewResource,
		cluster.NewResource,

		// Sprint 1: Simple resources
		certificate.NewResource,
		powerschedule.NewResource,
		vdiapp.NewResource,
		vdigateway.NewResource,
		containerscript.NewResource,

		// Sprint 2: Networking
		networkgroup.NewResource,
		networkpool.NewResource,
		networkpoolip.NewResource,
		networkpoolserver.NewResource,
		networkrouternat.NewResource,
		networkrouterfirewallrule.NewResource,
		networkrouterfirewallrulegroup.NewResource,
		networkfloatingip.NewResource,
		networkserver.NewResource,
		subnet.NewResource,
		securitygroup.NewResource,
		securitygrouprule.NewResource,

		// Sprint 3: Automation & Orchestration
		deployment.NewResource,

		// Sprint 4: Infrastructure & Compute
		clusternamespace.NewResource,
		clusteraffinitygroup.NewResource,
		clusteraffinitygroupmember.NewResource,
		cloudaffinitygroup.NewResource,
		cloudaffinitygroupmember.NewResource,
		storageserver.NewResource,
		storagevolume.NewResource,
		storagebucket.NewResource,

		// Sprint 5: Monitoring & Operations
		monitoringcheck.NewResource,
		monitoringalert.NewResource,
		monitoringgroup.NewResource,
		budget.NewResource,
		backupjob.NewResource,
		backuphost.NewResource,
		backupinstance.NewResource,

		// Sprint 6: Library & Provisioning
		optionlist.NewResource,
		provisioninglicense.NewResource,

		// Sprint 7: Identity, VDI & Governance
		vdipool.NewResource,
		settingwhitelabel.NewResource,

		// Multitenancy: ported from SDKv2 to the plugin framework (MORPH-16404)
		tenant.NewResource,

		// Appliance licence: ported from SDKv2 to the plugin framework so the
		// key can be write-only, with its digest kept in private state.
		license.NewResource,

		// Appliance settings: ported from SDKv2 to the plugin framework so the
		// SMTP and proxy passwords and the currency key can be write-only.
		cyphersecret.NewResource,
		settingappliance.NewResource,

		// Backup settings: ported from SDKv2 to the plugin framework, with
		// retention_count beside the deprecated retention_days; the same spec
		// generates the Ansible module.
		settingbackup.NewResource,

		// Plugin lifecycle management (Plugin Framework)
		plugin.NewResource,

		// MORPH-17745: virtual switch (framework)
		virtualswitch.NewResource,
	}

	return resources
}
