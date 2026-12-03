import { createFileRoute } from "@tanstack/react-router";

import {
	LoadingState,
	SettingsErrorView,
	SettingsView,
} from "../../components/settings/SettingsSections";
import { useMetricsInterval } from "../../hooks/useMetricsInterval";
import { useSettingsScreen } from "../../hooks/useSettingsScreen";

export const Route = createFileRoute("/_authed/settings")({
	component: SettingsPage,
});

function SettingsPage() {
	const screen = useSettingsScreen();
	const monitoring = useMetricsInterval();

	if (screen.state.kind === "loading") {
		return <LoadingState />;
	}

	if (screen.state.kind === "error") {
		return (
			<SettingsErrorView
				message={screen.state.message}
				onRetry={screen.retry}
			/>
		);
	}

	return (
		<SettingsView
			data={{
				session: screen.state.session,
				devices: screen.state.devices,
				health: screen.state.health,
			}}
			device={{
				busy: screen.logoutBusy,
				error: screen.logoutError,
				onLogout: screen.requestLogout,
			}}
			security={{
				notice: screen.securityNotice,
				busy: screen.passkeyBusy,
				onAdd: screen.addPasskey,
			}}
			devices={{
				revokingId: screen.revokingId,
				error: screen.devicesError,
				onRevoke: screen.revoke,
			}}
			deviceManagement={screen.deviceManagement}
			push={{
				supported: screen.push.supported,
				permission: screen.push.permission,
				subscribed: screen.push.subscribed,
				busy: screen.pushBusy,
				error: screen.pushError,
				onEnable: () => {
					screen.togglePush(true);
				},
				onDisable: () => {
					screen.togglePush(false);
				},
			}}
			monitoring={monitoring}
			logoutDialog={{
				open: screen.logoutOpen,
				busy: screen.logoutBusy,
				onCancel: screen.cancelLogout,
				onConfirm: screen.confirmLogout,
			}}
		/>
	);
}
