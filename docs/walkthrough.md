# Install TiinyOS Web over USB

These screenshots show the alpha.2 setup flow on a modified Pocket running firmware 0.1.62. We tested a development build with the Linux x64 launcher, a new SSH key and an empty installation folder. The narrow views use a desktop browser at phone widths.

[Platform commands](../README.md#start-here) · [Official Tiiny SSH guide](https://dev.tiiny.ai/#/api-reference-ssh) · [Testing checklist](../TESTING.md)

## 1. Connect the Pocket

Power the activated Pocket, unlock storage and connect its **To PC** port to your computer with a data cable. Run the setup program in a terminal. The first page runs on the computer. Keep that terminal open for password prompts.

<img src="setup.png" width="510" alt="Setup detected the USB link and filled the Pocket address">

The wizard recognizes the standard USB network and fills in the address. If you connect the cable later, choose **Detect USB**. For Wi-Fi, enter the Pocket’s local IPv4 address. The wizard supplies the usual SSH username and port. An address is a suggestion, so verify the device before signing in.

## 2. Set up SSH once

Already have a trusted SSH login? Skip to installation. Otherwise, choose **First time? Set up SSH**, review the explanation, then select **Set up SSH**.

<img src="walkthrough/enroll.png" width="510" alt="SSH setup explains the official CLI and terminal prompts">

Follow the terminal prompts to sign in, review Tiiny’s agreement and register your computer’s public key. If asked for a key path, use the suggested file ending in `.pub`. Keep the private key on your computer. Verify the device fingerprint independently before trusting a new SSH host. Setup checks that the registered key can log in.

## 3. Install the console

Choose **Install TiinyOS Web**. Compatibility checks run automatically. The default folder, `/data/tiinyos-web`, holds console releases, credentials, settings and operation records on the Pocket’s encrypted storage. Large model files stay where they are.

At the management key prompt, enter an existing key or type `pair` and follow the storage password prompt. Create a separate console password of at least 16 characters.

<img src="walkthrough/install-after.png" width="510" alt="Installation complete, with automatic startup and network choices">

## 4. Start the service and sign in

Choose the networks you want to use and select **Enable automatic startup**. To manage compatible services and workspaces, select **Advanced options → Start automatically with host integrations** instead. Confirm the destination and enter the Pocket owner’s sudo password in the terminal. Only one controller can manage the Pocket.

Open the HTTPS address printed by setup and [check its certificate](../README.md#console-access). Sign in with your new console password. The laptop can now disconnect. We tested the host integrations over USB HTTPS while storage was unlocked.

![Live browser login over USB HTTPS](walkthrough/real-login.png)

## 5. Explore a working installation

Open **Administrator** and scroll to **Workspace**. Use **Setup guide → Manage models** to see the accelerator budget. Here, 53 of 100 units are reserved. Searching for Qwen3 filters the list without changing any models.

![Manage models with working controls](walkthrough/real-models.png)

Open **Pocket settings** to manage device, network and workspace settings.

![Pocket settings](walkthrough/real-pocket-settings.png)

Choose **Pocket settings → Environments** to inspect a development container. This workspace already existed on the test Pocket. The installer does not create it automatically.

![Existing Debian workspace with terminal and file controls](walkthrough/real-env.png)

**Host services** shows the model restore policy and supported services. We enabled automatic restore, reloaded the page, verified the saved policy and disabled it again. Running models stayed loaded.

| Before | After confirmation |
| --- | --- |
| ![Restore disabled](walkthrough/real-services.png) | ![Restore enabled](walkthrough/real-enabled.png) |

### On a narrow screen

These are live pages at phone widths in a desktop browser. **Resources** shows current CPU, RAM and NPU use. The percentage of NPU capacity reserved by models is separate from current compute activity.

| Resources | Model search |
| --- | --- |
| <img src="walkthrough/real-mobile-resources.png" width="315" alt="Live resource counters"> | <img src="walkthrough/real-mobile-models.png" width="315" alt="Model search on a narrow screen"> |

## Try the offline tour

Open `offline-tour.html` without a Pocket. These examples use simulated data and reset on reload.

**Models → Profiles → Coding → Review plan** shows the effect of a switch. Keep the 8-unit transcriber, unload the 56-unit chat model and load the 78-unit coding model. That moves the total from 64 to 86 units. The offline tour never submits these actions.

![Simulated model switch with current and target capacity](walkthrough/tour-plan.png)

<details><summary>ZeroClaw installation and workspace options</summary>

![Simulated ZeroClaw installation choices](walkthrough/tour-agent.png)

![Simulated Debian workspace](walkthrough/tour-workspace.png)
</details>
