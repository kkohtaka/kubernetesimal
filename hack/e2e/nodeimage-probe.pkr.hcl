# The Packer builder of the experiment of issue #476. hack/e2e/nodeimage-probe-build.sh runs it with all variables
# set: it boots the base disk under QEMU with KVM, logs in with a key that a NoCloud seed gives to cloud-init, runs
# hack/e2e/nodeimage-probe-install.sh, and writes the disk to <output>/disk.qcow2.

packer {
  required_plugins {
    qemu = {
      source  = "github.com/hashicorp/qemu"
      version = "= 1.1.8"
    }
  }
}

variable "base" {
  type        = string
  description = "The path of the base disk."
}

variable "kubernetes_version" {
  type = string
}

variable "disk_size" {
  type        = string
  description = "The size of the disk. cloud-init grows the root file system to it when the build boots the disk."
}

variable "install_script" {
  type = string
}

variable "seed" {
  type        = string
  description = "A directory with the files user-data and meta-data of a NoCloud seed."
}

variable "ssh_key" {
  type        = string
  description = "The private key whose public key the seed authorizes for the default user."
}

variable "output" {
  type = string
}

source "qemu" "node" {
  iso_url          = "file://${var.base}"
  iso_checksum     = "none"
  disk_image       = true
  use_backing_file = false
  disk_size        = var.disk_size
  format           = "qcow2"
  disk_interface   = "virtio"
  # Blocks that the guest trims are dropped from the disk, as virt-sparsify drops them for virt-customize.
  disk_discard       = "unmap"
  disk_detect_zeroes = "unmap"
  net_device       = "virtio-net"
  accelerator      = "kvm"
  cpus             = 2
  memory           = 2048
  headless         = true

  cd_files = ["${var.seed}/user-data", "${var.seed}/meta-data"]
  cd_label = "cidata"

  communicator         = "ssh"
  ssh_username         = "ubuntu"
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

  # The default user stays, as in the base image, but without the key of this build. The session still works.
  provisioner "shell" {
    inline = ["sudo rm -f /home/ubuntu/.ssh/authorized_keys", "sudo fstrim --all --verbose"]
  }
}
