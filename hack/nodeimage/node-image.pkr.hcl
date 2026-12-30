# The Packer template of the node image. hack/nodeimage/build.sh runs it with all variables set: it boots the base
# disk under QEMU with KVM, logs in as the default user of the base with a key that a NoCloud seed gives to
# cloud-init, runs hack/nodeimage/install.sh as root, removes what identifies this one machine, and writes the disk
# to <output>/disk.qcow2.

packer {
  required_plugins {
    qemu = {
      source = "github.com/hashicorp/qemu"
      # hack/nodeimage/build.sh installs this version, checked against the SHA-256 that it pins, and stops when the two
      # differ: change both together.
      version = "= 1.1.8"
    }
  }
}

variable "base" {
  type        = string
  description = "The path of the base disk."
}

variable "kubernetes_version" {
  type        = string
  description = "The full Kubernetes version of the kubelet and kubeadm, such as v1.37.0."
}

variable "disk_size" {
  type        = string
  description = "The size of the disk. cloud-init grows the root file system to it when the build boots the disk."
}

variable "install_script" {
  type        = string
  description = "The path of hack/nodeimage/install.sh."
}

variable "seed" {
  type        = string
  description = "A directory with the files user-data and meta-data of a NoCloud seed."
}

variable "ssh_username" {
  type        = string
  description = "The default user of the base, to which the seed gives the key."
  default     = "ubuntu"
}

variable "ssh_key" {
  type        = string
  description = "The private key whose public key the seed authorizes for the default user."
}

variable "output" {
  type        = string
  description = "The directory that receives disk.qcow2. It must not exist."
}

source "qemu" "node" {
  iso_url          = "file://${var.base}"
  iso_checksum     = "none"
  disk_image       = true
  use_backing_file = false
  disk_size        = var.disk_size
  format           = "qcow2"
  disk_interface   = "virtio"
  # Blocks that the guest trims are dropped from the disk.
  disk_discard       = "unmap"
  disk_detect_zeroes = "unmap"
  net_device         = "virtio-net"
  accelerator        = "kvm"
  cpus               = 2
  memory             = 2048
  headless           = true

  cd_files = ["${var.seed}/user-data", "${var.seed}/meta-data"]
  cd_label = "cidata"

  communicator         = "ssh"
  ssh_username         = var.ssh_username
  ssh_private_key_file = var.ssh_key
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"

  output_directory = var.output
  vm_name          = "disk.qcow2"
  disk_compression = true
}

build {
  sources = ["source.qemu.node"]

  provisioner "shell" {
    script          = var.install_script
    execute_command = "chmod +x {{ .Path }}; sudo {{ .Path }} ${var.kubernetes_version}"
  }

  # Leave a cloud image behind: cloud-init runs again on the next boot, and the image carries no package lists, no
  # state of this boot, and no identity of this machine: no SSH host keys, no machine ID, and not the key of this
  # build. The default user of the base stays. The session of Packer keeps working until the shutdown.
  provisioner "shell" {
    inline = [
      "sudo apt-get clean",
      "sudo rm -rf /var/lib/apt/lists/*",
      "sudo cloud-init clean --logs --seed",
      "sudo rm -f /etc/ssh/ssh_host_*",
      "sudo truncate -s 0 /etc/machine-id",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo rm -f /home/${var.ssh_username}/.ssh/authorized_keys",
      "sudo fstrim --all --verbose",
    ]
  }
}
