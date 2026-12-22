terraform {
  required_version = ">= 1.9"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "aws" {
  region = var.region
}

variable "region" {
  type    = string
  default = "ap-northeast-1"
}

variable "bucket_name" {
  type        = string
  description = "Globally unique S3 bucket name."
}

variable "frontend_origin" {
  type        = string
  description = "Origin the pages are served from, such as https://vault.example.com."
}
